package domain

import (
	"fmt"
	"sort"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/platform/audit"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
)

// maxBackdate is how far back an empty bin can be reported.
const maxBackdate = 7 * 24 * time.Hour

// raise turns a card into a signal. The caller has checked the card.
func (s *Service) raise(tx *store.Tx, actor string, l Loop, c *Card, at time.Time, ref string) (Signal, error) {
	others := s.cards.Count(tx, func(o Card) bool { return o.LoopID == l.ID && o.ID != c.ID && o.Full() })
	x := Signal{
		CardID: c.ID, LoopID: l.ID, Status: SignalOpen, Used: c.Fill, Qty: l.Qty, At: at.UTC(), By: actor,
		Due: s.calendar(tx).Add(at, hours(l.LeadHours)), LastBin: others == 0 && c.Fill > 0, Ref: ref,
	}
	if err := s.signals.Insert(tx, &x); err != nil {
		return x, err
	}
	c.SignalID = x.ID
	return x, s.cards.Update(tx, c)
}

// syncStarved opens or closes the record of an empty line after any change to
// the cards of a loop. Only a loop whose card goes back empty can tell that
// the line is empty; with the first-piece rule the last container is open.
func (s *Service) syncStarved(tx *store.Tx, l Loop, signalID int64, at time.Time) error {
	cards := s.cards.List(tx, func(c Card) bool { return c.LoopID == l.ID && c.Status == CardActive })
	full := 0
	for _, c := range cards {
		if c.Full() {
			full++
		}
	}
	open, found := s.starvations.First(tx, func(v Starvation) bool { return v.LoopID == l.ID && v.EndAt.IsZero() })
	starved := l.Active && l.Trigger == TriggerEmpty && len(cards) > 0 && full == 0
	switch {
	case starved && !found:
		return s.starvations.Insert(tx, &Starvation{LoopID: l.ID, SignalID: signalID, StartAt: at.UTC()})
	case !starved && found:
		open.EndAt = at.UTC()
		return s.starvations.Update(tx, &open)
	}
	return nil
}

// findCard reads a card number as printed. Case does not matter.
func (s *Service) findCard(tx *store.Tx, number string) (Card, error) {
	number = code(number)
	c, found := s.cards.First(tx, func(c Card) bool { return c.Code() == number })
	if !found {
		return c, fault.Invalid("card", "There is no card %s.", number)
	}
	return c, nil
}

func (s *Service) trigger(tx *store.Tx, actor string, c Card, at time.Time, ref string) (Signal, error) {
	c, l, err := s.activeCard(tx, c.ID)
	if err != nil {
		return Signal{}, err
	}
	if !l.Active {
		return Signal{}, fault.Invalid("card", "The loop of %s is paused. Ask the material planner.", c.Code())
	}
	if c.SignalID != 0 {
		x, err := s.signals.Get(tx, c.SignalID)
		if err != nil {
			return x, err
		}
		return x, fault.Invalid("card", "%s was already sent back on %s and is not delivered yet (%s).", c.Code(), moment(x.At), x.StatusText())
	}
	now := time.Now()
	switch {
	case at.IsZero():
		at = now
	case at.After(now.Add(time.Minute)):
		return Signal{}, fault.Invalid("at", "The time is in the future.")
	case at.Before(now.Add(-maxBackdate)):
		return Signal{}, fault.Invalid("at", "The time is more than seven days ago.")
	case at.Before(c.Since):
		return Signal{}, fault.Invalid("at", "This container was only delivered on %s.", moment(c.Since))
	}
	x, err := s.raise(tx, actor, l, &c, at, ref)
	if err != nil {
		return x, err
	}
	if err := s.syncStarved(tx, l, x.ID, at); err != nil {
		return x, err
	}
	return x, s.audit.Add(tx, actor, "signalled", "signal", x.ID, c.Code()+", due "+moment(x.Due))
}

// TriggerCard sends the card of an empty container back. A zero time means
// now.
func (s *Service) TriggerCard(actor string, cardID int64, at time.Time) (Signal, error) {
	var x Signal
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.cards.Get(tx, cardID)
		if err != nil {
			return err
		}
		x, err = s.trigger(tx, actor, c, at, "")
		return err
	})
	return x, err
}

// TriggerFromSystem is TriggerCard for buttons and sensors, which repeat a
// message when they get no answer. A repeated ref, or a card that is already
// signalled, returns the existing signal and books nothing.
func (s *Service) TriggerFromSystem(actor, number string, at time.Time, ref string) (x Signal, repeated bool, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		if ref != "" {
			if old, found := s.signals.First(tx, func(x Signal) bool { return x.Ref == ref }); found {
				x, repeated = old, true
				return nil
			}
		}
		c, err := s.findCard(tx, number)
		if err != nil {
			return err
		}
		if c.Status == CardActive && c.SignalID != 0 {
			repeated = true
			x, err = s.signals.Get(tx, c.SignalID)
			return err
		}
		x, err = s.trigger(tx, actor, c, at, ref)
		return err
	})
	return x, repeated, err
}

// Scan steps.
const (
	ScanEmpty   = "empty"
	ScanPick    = "pick"
	ScanDeliver = "deliver"
)

// Scan books one step for a scanned card and returns what happened. Steps are
// explicit, so that a double scan is refused instead of moving the card on.
func (s *Service) Scan(actor, step, number string) (string, error) {
	var text string
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.findCard(tx, number)
		if err != nil {
			return err
		}
		if step == ScanEmpty {
			x, err := s.trigger(tx, actor, c, time.Time{}, "")
			text = fmt.Sprintf("%s signalled. Refill due %s.", c.Code(), moment(x.Due))
			return err
		}
		if _, _, err = s.activeCard(tx, c.ID); err != nil {
			return err
		}
		if c.SignalID == 0 {
			return fault.Invalid("card", "%s has no running signal. Its container should stand full at the line.", c.Code())
		}
		x, err := s.signals.Get(tx, c.SignalID)
		if err != nil {
			return err
		}
		if step == ScanPick {
			if !x.Waiting() {
				return fault.Invalid("card", "%s was already picked by %s on %s.", c.Code(), x.PickedBy, moment(x.PickedAt))
			}
			text = c.Code() + " picked."
			_, err = s.pick(tx, actor, []Signal{x})
			return err
		}
		if x.Status != SignalPicked {
			return fault.Invalid("card", "%s has not been picked yet.", c.Code())
		}
		text = c.Code() + " delivered."
		if err := s.deliver(tx, actor, x, x.Qty); err != nil {
			return err
		}
		return s.closeTrip(tx, x.TripID)
	})
	return text, err
}

// pick puts signals on a trip. Somebody who is already on a trip of the same
// route adds to it.
func (s *Service) pick(tx *store.Tx, actor string, list []Signal) (Trip, error) {
	var t Trip
	for i, x := range list {
		l, err := s.loops.Get(tx, x.LoopID)
		if err != nil {
			return t, err
		}
		p, err := s.points.Get(tx, l.PointID)
		if err != nil {
			return t, err
		}
		if i == 0 {
			var found bool
			t, found = s.trips.First(tx, func(t Trip) bool { return t.RouteID == p.RouteID && t.By == actor && t.EndedAt.IsZero() })
			if !found {
				t = Trip{RouteID: p.RouteID, By: actor}
				if err := s.trips.Insert(tx, &t); err != nil {
					return t, err
				}
			}
		}
		if p.RouteID != t.RouteID {
			return t, fault.Invalid("", "The ticked containers belong to different routes. Pick one route at a time.")
		}
		x.Status, x.TripID, x.PickedAt, x.PickedBy = SignalPicked, t.ID, time.Now().UTC(), actor
		if err := s.signals.Update(tx, &x); err != nil {
			return t, err
		}
	}
	return t, s.audit.Add(tx, actor, "picked", "trip", t.ID, fmt.Sprintf("%d container(s)", len(list)))
}

// Pick starts a trip with the given signals.
func (s *Service) Pick(actor string, ids []int64) (Trip, error) {
	var t Trip
	if len(ids) == 0 {
		return t, fault.Invalid("", "Tick at least one container.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		var list []Signal
		for _, id := range ids {
			x, err := s.signals.Get(tx, id)
			if err != nil {
				return err
			}
			if !x.Waiting() {
				return fault.Invalid("", "Signal %d is no longer waiting (%s). Reload the pull list.", x.ID, x.StatusText())
			}
			list = append(list, x)
		}
		var err error
		t, err = s.pick(tx, actor, list)
		return err
	})
	return t, err
}

func (s *Service) deliver(tx *store.Tx, actor string, x Signal, qty int64) error {
	c, l, err := s.activeCard(tx, x.CardID)
	if err != nil {
		return err
	}
	if qty < 1 || qty > x.Qty {
		return fault.Invalid("", "%s takes 1 to %d pieces.", c.Code(), x.Qty)
	}
	now := time.Now().UTC()
	x.Status, x.Delivered, x.DeliveredAt, x.DeliveredBy = SignalDelivered, qty, now, actor
	if err := s.signals.Update(tx, &x); err != nil {
		return err
	}
	c.SignalID, c.Fill, c.Since = 0, qty, now
	if err := s.cards.Update(tx, &c); err != nil {
		return err
	}
	if err := s.syncStarved(tx, l, 0, now); err != nil {
		return err
	}
	return s.audit.Add(tx, actor, "delivered", "signal", x.ID, fmt.Sprintf("%s, %d of %d pieces", c.Code(), qty, x.Qty))
}

// closeTrip ends a trip when nothing is left on the cart.
func (s *Service) closeTrip(tx *store.Tx, id int64) error {
	if s.signals.Count(tx, func(x Signal) bool { return x.TripID == id && x.Status == SignalPicked }) > 0 {
		return nil
	}
	t, err := s.trips.Get(tx, id)
	if err != nil {
		return err
	}
	t.EndedAt = time.Now().UTC()
	return s.trips.Update(tx, &t)
}

// Deliver books containers of a trip, keyed by signal, with the pieces that
// were really in them. Signals that are not named stay on the cart.
func (s *Service) Deliver(actor string, tripID int64, pieces map[int64]int64) error {
	if len(pieces) == 0 {
		return fault.Invalid("", "Enter the pieces of at least one container.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.trips.Get(tx, tripID); err != nil {
			return err
		}
		done := 0
		for _, x := range s.signals.List(tx, func(x Signal) bool { return x.TripID == tripID }) {
			qty, named := pieces[x.ID]
			if !named {
				continue
			}
			if x.Status != SignalPicked {
				return fault.Invalid("", "Signal %d is not on the cart any more (%s).", x.ID, x.StatusText())
			}
			if err := s.deliver(tx, actor, x, qty); err != nil {
				return err
			}
			done++
		}
		if done != len(pieces) {
			return fault.Invalid("", "A container is not on this trip. Reload the page.")
		}
		return s.closeTrip(tx, tripID)
	})
}

// PutBack returns a picked container to the store and its signal to the pull
// list.
func (s *Service) PutBack(actor string, signalID int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.signals.Get(tx, signalID)
		if err != nil {
			return err
		}
		if x.Status != SignalPicked {
			return fault.Invalid("", "This container is not on a cart (%s).", x.StatusText())
		}
		trip := x.TripID
		x.Status, x.TripID, x.PickedAt, x.PickedBy = SignalOpen, 0, time.Time{}, ""
		if err := s.signals.Update(tx, &x); err != nil {
			return err
		}
		if err := s.closeTrip(tx, trip); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "put back", "signal", signalID, reason)
	})
}

// CancelSignal takes back a card that was sent by mistake. The container
// counts as full again.
func (s *Service) CancelSignal(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.signals.Get(tx, id)
		if err != nil {
			return err
		}
		if !x.Waiting() {
			return fault.Invalid("", "Only a signal that waits to be picked can be cancelled (%s).", x.StatusText())
		}
		c, l, err := s.activeCard(tx, x.CardID)
		if err != nil {
			return err
		}
		if x.Used == 0 {
			return fault.Invalid("", "This is the first filling of a new container. Withdraw the card instead.")
		}
		x.Status, x.EndNote = SignalCancelled, reason
		if err := s.signals.Update(tx, &x); err != nil {
			return err
		}
		c.SignalID = 0
		if err := s.cards.Update(tx, &c); err != nil {
			return err
		}
		// The line was never empty if this signal was the mistake.
		if v, found := s.starvations.First(tx, func(v Starvation) bool { return v.SignalID == id && v.EndAt.IsZero() }); found {
			if err := s.starvations.Delete(tx, v.ID); err != nil {
				return err
			}
		}
		if err := s.syncStarved(tx, l, 0, time.Now().UTC()); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "cancelled", "signal", id, reason)
	})
}

// SetShort records that the store cannot fill the container, and until when.
func (s *Service) SetShort(actor string, id int64, reason string, until time.Time) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.signals.Get(tx, id)
		if err != nil {
			return err
		}
		if !x.Waiting() {
			return fault.Invalid("", "This signal does not wait to be picked (%s).", x.StatusText())
		}
		if !until.IsZero() && until.Before(Today()) {
			return fault.Invalid("until", "The expected date is in the past.")
		}
		x.Status, x.WasShort, x.ShortReason, x.ShortUntil = SignalShort, true, reason, until
		if err := s.signals.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "store short", "signal", id, reason)
	})
}

// ClearShort puts the signal back on the list when goods have arrived.
func (s *Service) ClearShort(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		x, err := s.signals.Get(tx, id)
		if err != nil {
			return err
		}
		if x.Status != SignalShort {
			return fault.Invalid("", "The store is not marked as short for this signal.")
		}
		x.Status = SignalOpen
		if err := s.signals.Update(tx, &x); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "goods arrived", "signal", id, "")
	})
}

// SignalRow is a signal with everything a list shows.
type SignalRow struct {
	Signal
	Card      Card
	Loop      Loop
	Part      Part
	Point     Point
	Route     Route
	Took      time.Duration // working time from signal to delivery, or until now
	LineEmpty bool          // the line stands without a full container right now
}

// signalRows returns signals, newest first.
func (s *Service) signalRows(tx *store.Tx, keep func(Signal) bool) []SignalRow {
	cal := s.calendar(tx)
	empty := make(map[int64]bool)
	for _, v := range s.starvations.List(tx, func(v Starvation) bool { return v.EndAt.IsZero() }) {
		empty[v.LoopID] = true
	}
	list := s.signals.List(tx, keep)
	out := make([]SignalRow, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		r := SignalRow{Signal: list[i]}
		r.Card, _ = s.cards.Get(tx, r.CardID)
		r.Loop, _ = s.loops.Get(tx, r.LoopID)
		r.Part, _ = s.parts.Get(tx, r.Loop.PartID)
		r.Point, _ = s.points.Get(tx, r.Loop.PointID)
		r.Route, _ = s.routes.Get(tx, r.Point.RouteID)
		switch {
		case r.Status == SignalDelivered:
			r.Took = cal.Between(r.At, r.DeliveredAt)
		case r.Running():
			r.Took = cal.Between(r.At, time.Now())
			r.LineEmpty = empty[r.LoopID]
		}
		out = append(out, r)
	}
	return out
}

// Signals searches the refills with from <= signal time < to, newest first.
// status is a signal state, "late" or "".
func (s *Service) Signals(q, status string, from, to time.Time) ([]SignalRow, error) {
	out := []SignalRow{}
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.signalRows(tx, func(x Signal) bool {
			return (status == "" || x.Status == status || (status == "late" && x.Late())) &&
				(from.IsZero() || !x.At.Before(from)) && (to.IsZero() || x.At.Before(to))
		}) {
			if has(r.Card.Code()+" "+r.Part.Label()+" "+r.Point.Label()+" "+r.By, q) {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

// PullList returns what has to be picked, the most urgent first: empty lines,
// then by due time.
func (s *Service) PullList(routeID int64) ([]SignalRow, error) {
	out := []SignalRow{}
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.signalRows(tx, Signal.Waiting) {
			if routeID == 0 || r.Route.ID == routeID {
				out = append(out, r)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].LineEmpty != out[b].LineEmpty {
			return out[a].LineEmpty
		}
		if !out[a].Due.Equal(out[b].Due) {
			return out[a].Due.Before(out[b].Due)
		}
		return out[a].ID < out[b].ID
	})
	return out, err
}

// SignalView is a signal with its history.
type SignalView struct {
	SignalRow
	History []audit.Entry
}

// SignalByID returns one signal.
func (s *Service) SignalByID(id int64) (SignalView, error) {
	var v SignalView
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.signals.Get(tx, id); err != nil {
			return err
		}
		v.SignalRow = s.signalRows(tx, func(x Signal) bool { return x.ID == id })[0]
		v.History = s.audit.For(tx, "signal", id)
		return nil
	})
	return v, err
}

// TripRow is a trip with its containers in the order of the stops.
type TripRow struct {
	Trip
	Route  Route
	Items  []SignalRow
	OnCart int
	Took   time.Duration // clock time from the first pick to the last delivery
}

func (s *Service) tripRows(tx *store.Tx, keep func(Trip) bool) []TripRow {
	items := make(map[int64][]SignalRow)
	for _, r := range s.signalRows(tx, func(x Signal) bool { return x.TripID != 0 }) {
		items[r.TripID] = append(items[r.TripID], r)
	}
	trips := s.trips.List(tx, keep)
	out := make([]TripRow, 0, len(trips))
	for i := len(trips) - 1; i >= 0; i-- {
		t := TripRow{Trip: trips[i], Items: items[trips[i].ID]}
		t.Route, _ = s.routes.Get(tx, t.RouteID)
		for _, r := range t.Items {
			if r.Status == SignalPicked {
				t.OnCart++
			}
		}
		if t.EndedAt.IsZero() {
			t.Took = time.Since(t.CreatedAt)
		} else {
			t.Took = t.EndedAt.Sub(t.CreatedAt)
		}
		sort.SliceStable(t.Items, func(a, b int) bool {
			if t.Items[a].Point.Stop != t.Items[b].Point.Stop {
				return t.Items[a].Point.Stop < t.Items[b].Point.Stop
			}
			return t.Items[a].Point.Code < t.Items[b].Point.Code
		})
		out = append(out, t)
	}
	return out
}

// Trips lists trips, newest first.
func (s *Service) Trips(openOnly bool, routeID int64) ([]TripRow, error) {
	var out []TripRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.tripRows(tx, func(t Trip) bool {
			return (!openOnly || t.EndedAt.IsZero()) && (routeID == 0 || t.RouteID == routeID)
		})
		return nil
	})
	return out, err
}

// TripByID returns one trip.
func (s *Service) TripByID(id int64) (TripRow, error) {
	var t TripRow
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.trips.Get(tx, id); err != nil {
			return err
		}
		t = s.tripRows(tx, func(t Trip) bool { return t.ID == id })[0]
		return nil
	})
	return t, err
}
