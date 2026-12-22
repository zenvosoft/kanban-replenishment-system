package domain

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/platform/audit"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
)

// Loop states, worst first.
const (
	StateEmpty  = "empty"   // no full container is left at the line
	StateLate   = "late"    // a refill is past its due time
	StateRisk   = "risk"    // the line runs out before the refill is due
	StateCheck  = "check"   // should have run out by now, but no card came back
	StateRefill = "refill"  // a refill is under way and in time
	StateOK     = "ok"      // all containers are full
	StateNone   = "nocards" // no cards issued
	StatePaused = "paused"
)

var stateTexts = map[string][2]string{
	StateEmpty:  {"bad", "Line empty"},
	StateLate:   {"bad", "Refill late"},
	StateRisk:   {"warn", "Runs out before refill"},
	StateCheck:  {"warn", "Check the rack"},
	StateRefill: {"info", "Refill running"},
	StateOK:     {"good", "Full"},
	StateNone:   {"muted", "No cards"},
	StatePaused: {"muted", "Paused"},
}

// LoopRow is a loop with what is known about it right now.
type LoopRow struct {
	Loop
	Part    Part
	Point   Point
	Route   Route
	Issued  int       // active cards
	FullNow int       // full containers at the line
	Running int       // refills under way
	Stock   int64     // pieces at the line at the last signal, plus deliveries since
	Last    time.Time // last signal
	RunOut  time.Time // estimate; zero if it cannot be estimated
	NextDue time.Time // earliest due time of a running refill
	AnyLate bool
	Needed  int64 // cards by the formula
	State   string
}

// StateText is the state in words.
func (l LoopRow) StateText() string { return stateTexts[l.State][1] }

// StateKind is the badge colour.
func (l LoopRow) StateKind() string { return stateTexts[l.State][0] }

// Trouble reports whether somebody should act.
func (l LoopRow) Trouble() bool {
	return l.State == StateEmpty || l.State == StateLate || l.State == StateRisk || l.State == StateCheck
}

// Outdated reports whether cards are in use that show old text.
func (c CardRow) Outdated() bool { return c.Status == CardActive && c.Rev != c.LoopRev }

// loopRows builds the rows for all loops accepted by keep.
//
// Run-out estimate: at the moment of the last signal, the pieces at the line
// were the full containers, plus the container just opened if the card goes
// back with the first piece. Containers delivered since then come on top.
//
//	run-out = last signal + pieces / (daily demand / working hours per day), in working time
func (s *Service) loopRows(tx *store.Tx, keep func(Loop) bool) []LoopRow {
	cal := s.calendar(tx)
	now := time.Now()
	loops := s.loops.List(tx, keep)
	rows := make(map[int64]*LoopRow, len(loops))
	out := make([]LoopRow, len(loops))
	for i, l := range loops {
		out[i].Loop = l
		rows[l.ID] = &out[i]
		r := &out[i]
		r.Part, _ = s.parts.Get(tx, l.PartID)
		r.Point, _ = s.points.Get(tx, l.PointID)
		r.Route, _ = s.routes.Get(tx, r.Point.RouteID)
		r.Needed = Cards(l.DailyDemand, cal.Hours, l.LeadHours, l.Safety, l.Qty, l.Trigger)
	}
	for _, c := range s.cards.List(tx, func(c Card) bool { return c.Status == CardActive }) {
		r := rows[c.LoopID]
		if r == nil {
			continue
		}
		r.Issued++
		if c.Full() {
			r.FullNow++
			r.Stock += c.Fill
		}
	}
	opened := make(map[int64]int64) // pieces in the container of the last signal
	for _, x := range s.signals.List(tx, func(x Signal) bool { return x.Status != SignalCancelled }) {
		r := rows[x.LoopID]
		if r == nil {
			continue
		}
		if x.At.After(r.Last) {
			r.Last, opened[x.LoopID] = x.At, x.Used
		}
		if x.Running() {
			r.Running++
			r.AnyLate = r.AnyLate || x.Late()
			if r.NextDue.IsZero() || x.Due.Before(r.NextDue) {
				r.NextDue = x.Due
			}
		}
	}
	for i := range out {
		r := &out[i]
		if r.Trigger == TriggerFirst {
			r.Stock += opened[r.ID]
		}
		if r.DailyDemand > 0 && !r.Last.IsZero() {
			r.RunOut = cal.Add(r.Last, hours(float64(r.Stock)*cal.Hours/r.DailyDemand))
		}
		switch {
		case !r.Active:
			r.State = StatePaused
		case r.Issued == 0:
			r.State = StateNone
		case r.FullNow == 0 && r.Trigger == TriggerEmpty:
			r.State = StateEmpty
		case r.AnyLate:
			r.State = StateLate
		case r.Running > 0 && !r.RunOut.IsZero() && r.RunOut.Before(r.NextDue):
			r.State = StateRisk
		case r.Running > 0:
			r.State = StateRefill
		case !r.RunOut.IsZero() && r.RunOut.Before(now):
			r.State = StateCheck
		default:
			r.State = StateOK
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Point.Code != out[b].Point.Code {
			return out[a].Point.Code < out[b].Point.Code
		}
		return out[a].Part.Number < out[b].Part.Number
	})
	return out
}

// Loops searches the loops. state is a loop state, "trouble" or "". Paused
// loops are only listed when asked for.
func (s *Service) Loops(q, state string, routeID int64) ([]LoopRow, error) {
	out := []LoopRow{}
	err := s.db.View(func(tx *store.Tx) error {
		for _, l := range s.loopRows(tx, func(l Loop) bool { return l.Active != (state == StatePaused) }) {
			if state != "" && state != l.State && !(state == "trouble" && l.Trouble()) {
				continue
			}
			if routeID != 0 && l.Route.ID != routeID {
				continue
			}
			if has(l.Part.Label()+" "+l.Point.Label()+" "+l.Point.Line+" "+l.Source, q) {
				out = append(out, l)
			}
		}
		return nil
	})
	return out, err
}

// CardRow is a card with its running signal.
type CardRow struct {
	Card
	LoopRev int64
	Signal  Signal // zero when none is running
}

func (s *Service) cardRows(tx *store.Tx, keep func(Card) bool) []CardRow {
	var out []CardRow
	for _, c := range s.cards.List(tx, keep) {
		row := CardRow{Card: c}
		if l, err := s.loops.Get(tx, c.LoopID); err == nil {
			row.LoopRev = l.Rev
		}
		if c.SignalID != 0 {
			row.Signal, _ = s.signals.Get(tx, c.SignalID)
		}
		out = append(out, row)
	}
	return out
}

// LoopView is everything on a loop's page.
type LoopView struct {
	LoopRow
	Cards   []CardRow
	Recent  []SignalRow
	History []audit.Entry
}

// LoopByID returns a loop with its cards and last refills.
func (s *Service) LoopByID(id int64) (LoopView, error) {
	var v LoopView
	err := s.db.View(func(tx *store.Tx) error {
		if _, err := s.loops.Get(tx, id); err != nil {
			return err
		}
		v.LoopRow = s.loopRows(tx, func(l Loop) bool { return l.ID == id })[0]
		v.Cards = s.cardRows(tx, func(c Card) bool { return c.LoopID == id })
		v.Recent = s.signalRows(tx, func(x Signal) bool { return x.LoopID == id })
		v.Recent = v.Recent[:min(len(v.Recent), 15)]
		v.History = s.audit.For(tx, "loop", id)
		return nil
	})
	return v, err
}

func (s *Service) checkLoop(tx *store.Tx, id int64, in Loop) error {
	part, err := s.parts.Get(tx, in.PartID)
	if err != nil || !part.Active {
		return fault.Invalid("part_id", "Choose a part that is in use.")
	}
	point, err := s.points.Get(tx, in.PointID)
	if err != nil || !point.Active {
		return fault.Invalid("point_id", "Choose a point of use that is in use.")
	}
	if in.Active {
		if _, dup := s.loops.First(tx, func(l Loop) bool {
			return l.Active && l.PartID == in.PartID && l.PointID == in.PointID && l.ID != id
		}); dup {
			return fault.Invalid("part_id", "%s already has an active loop at %s.", part.Number, point.Code)
		}
	}
	switch {
	case in.Qty < 1:
		return fault.Invalid("qty", "A container holds at least one piece.")
	case in.LeadHours <= 0:
		return fault.Invalid("lead_hours", "The replenishment time must be above zero.")
	case in.DailyDemand < 0 || in.Safety < 0:
		return fault.Invalid("daily_demand", "Demand and safety cannot be negative.")
	case in.Trigger != TriggerEmpty && in.Trigger != TriggerFirst:
		return fault.Invalid("trigger", "Choose when the card goes back.")
	}
	return nil
}

func (s *Service) createLoop(tx *store.Tx, actor string, in *Loop) error {
	in.Active, in.Rev = true, 1
	if err := s.checkLoop(tx, 0, *in); err != nil {
		return err
	}
	if err := s.loops.Insert(tx, in); err != nil {
		return err
	}
	part, _ := s.parts.Get(tx, in.PartID)
	point, _ := s.points.Get(tx, in.PointID)
	return s.audit.Add(tx, actor, "created", "loop", in.ID, fmt.Sprintf("%s at %s, %d in a container", part.Number, point.Code, in.Qty))
}

// CreateLoop adds a loop. Cards are issued separately.
func (s *Service) CreateLoop(actor string, in Loop) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error { return s.createLoop(tx, actor, &in) })
	return in.ID, err
}

// UpdateLoop changes a loop. Part and point stay: moving a part to another
// station is a new loop with new cards.
func (s *Service) UpdateLoop(actor string, id int64, in Loop) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.loops.Get(tx, id)
		if err != nil {
			return err
		}
		in.PartID, in.PointID = l.PartID, l.PointID
		if in.Active || l.Active {
			if err := s.checkLoop(tx, id, in); err != nil {
				return err
			}
		}
		if l.Active && !in.Active {
			if n := s.signals.Count(tx, func(x Signal) bool { return x.LoopID == id && x.Running() }); n > 0 {
				return fault.Invalid("active", "%d refill(s) are still running. Deliver or cancel them before you pause the loop.", n)
			}
		}
		if l.Source != in.Source || l.Container != in.Container || l.Qty != in.Qty || l.Trigger != in.Trigger {
			l.Rev++
		}
		l.Source, l.Container, l.Qty, l.Trigger = in.Source, in.Container, in.Qty, in.Trigger
		l.DailyDemand, l.LeadHours, l.Safety, l.Note, l.Active = in.DailyDemand, in.LeadHours, in.Safety, in.Note, in.Active
		if err := s.loops.Update(tx, &l); err != nil {
			return err
		}
		if err := s.syncStarved(tx, l, 0, time.Now().UTC()); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "loop", id, fmt.Sprintf("%d per container, demand %g a day, %g h, safety %g%%, active %t",
			l.Qty, l.DailyDemand, l.LeadHours, l.Safety, l.Active))
	})
}

// nextSeq is one above the highest number ever used, so that a lost card can
// never be mistaken for a new one.
func (s *Service) nextSeq(tx *store.Tx, loopID int64) int64 {
	last := int64(0)
	for _, c := range s.cards.List(tx, func(c Card) bool { return c.LoopID == loopID }) {
		last = max(last, c.Seq)
	}
	return last + 1
}

// issueCards adds n cards. With full set, the containers already stand full at
// the line. Otherwise every new card starts as a signal, which fills the loop.
func (s *Service) issueCards(tx *store.Tx, actor string, l Loop, n int64, full bool) error {
	if !l.Active {
		return fault.Invalid("", "This loop is paused.")
	}
	if n < 1 || n > 50 {
		return fault.Invalid("count", "Issue between 1 and 50 cards at a time.")
	}
	seq := s.nextSeq(tx, l.ID)
	now := time.Now().UTC()
	for i := range n {
		c := Card{LoopID: l.ID, Seq: seq + i, Status: CardActive, Fill: l.Qty}
		if err := s.cards.Insert(tx, &c); err != nil {
			return err
		}
		if !full {
			c.Fill = 0
			if _, err := s.raise(tx, actor, l, &c, now, ""); err != nil {
				return err
			}
		}
	}
	if full {
		if err := s.syncStarved(tx, l, 0, now); err != nil {
			return err
		}
	}
	how := "containers full at the line"
	if !full {
		how = "to be filled"
	}
	return s.audit.Add(tx, actor, "issued cards", "loop", l.ID, fmt.Sprintf("%d, %s", n, how))
}

// IssueCards adds cards to a loop.
func (s *Service) IssueCards(actor string, loopID, n int64, full bool) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.loops.Get(tx, loopID)
		if err != nil {
			return err
		}
		return s.issueCards(tx, actor, l, n, full)
	})
}

// MarkPrinted records that all cards of a loop were printed with the current
// text.
func (s *Service) MarkPrinted(actor string, loopID int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		l, err := s.loops.Get(tx, loopID)
		if err != nil {
			return err
		}
		cards := s.cards.List(tx, func(c Card) bool { return c.LoopID == loopID && c.Status == CardActive })
		if len(cards) == 0 {
			return fault.Invalid("", "This loop has no cards to print.")
		}
		for _, c := range cards {
			c.Rev, c.PrintedAt = l.Rev, time.Now().UTC()
			if err := s.cards.Update(tx, &c); err != nil {
				return err
			}
		}
		return s.audit.Add(tx, actor, "printed cards", "loop", loopID, fmt.Sprintf("%d cards, revision %d", len(cards), l.Rev))
	})
}

func (s *Service) activeCard(tx *store.Tx, id int64) (Card, Loop, error) {
	c, err := s.cards.Get(tx, id)
	if err != nil {
		return c, Loop{}, err
	}
	l, err := s.loops.Get(tx, c.LoopID)
	if err != nil {
		return c, l, err
	}
	switch c.Status {
	case CardLost:
		text := "Destroy it if you have found it."
		if r, err := s.cards.Get(tx, c.ReplacedBy); err == nil {
			text = "It was replaced by " + r.Code() + ". Destroy the old card."
		}
		return c, l, fault.Invalid("card", "%s was reported lost. %s", c.Code(), text)
	case CardWithdrawn:
		return c, l, fault.Invalid("card", "%s was withdrawn from the loop. Destroy the card.", c.Code())
	}
	return c, l, nil
}

// WithdrawCard takes one container out of its loop and returns the loop.
func (s *Service) WithdrawCard(actor string, id int64, reason string) (int64, error) {
	var loopID int64
	err := s.db.Update(func(tx *store.Tx) error {
		c, l, err := s.activeCard(tx, id)
		if err != nil {
			return err
		}
		loopID = l.ID
		now := time.Now().UTC()
		if c.SignalID != 0 {
			x, err := s.signals.Get(tx, c.SignalID)
			if err != nil {
				return err
			}
			if !x.Waiting() {
				return fault.Invalid("", "The container of %s is on the way. Deliver it or put it back first.", c.Code())
			}
			x.Status, x.EndNote = SignalCancelled, "Card withdrawn: "+reason
			if err := s.signals.Update(tx, &x); err != nil {
				return err
			}
		}
		c.Status, c.SignalID, c.EndedAt = CardWithdrawn, 0, now
		if err := s.cards.Update(tx, &c); err != nil {
			return err
		}
		if err := s.syncStarved(tx, l, 0, now); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "withdrew card", "loop", l.ID, c.Code()+": "+reason)
	})
	return loopID, err
}

// ReplaceLostCard ends a lost card and issues its replacement. The container
// and a running refill carry on under the new number.
func (s *Service) ReplaceLostCard(actor string, id int64, note string) (Card, error) {
	var fresh Card
	err := s.db.Update(func(tx *store.Tx) error {
		c, l, err := s.activeCard(tx, id)
		if err != nil {
			return err
		}
		fresh = Card{LoopID: l.ID, Seq: s.nextSeq(tx, l.ID), Status: CardActive, SignalID: c.SignalID, Fill: c.Fill, Since: c.Since}
		if err := s.cards.Insert(tx, &fresh); err != nil {
			return err
		}
		if c.SignalID != 0 {
			x, err := s.signals.Get(tx, c.SignalID)
			if err != nil {
				return err
			}
			x.CardID = fresh.ID
			if err := s.signals.Update(tx, &x); err != nil {
				return err
			}
		}
		c.Status, c.SignalID, c.EndedAt, c.ReplacedBy = CardLost, 0, time.Now().UTC(), fresh.ID
		if err := s.cards.Update(tx, &c); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "replaced lost card", "loop", l.ID, fmt.Sprintf("%s by %s. %s", c.Code(), fresh.Code(), note))
	})
	return fresh, err
}

// ImportColumns is the column order of a loop import.
var ImportColumns = []string{
	"part", "description", "unit", "point", "point_name", "line", "route", "source", "container",
	"qty", "daily_demand", "lead_hours", "safety_pct", "trigger", "cards",
}

// ImportLoops adds loops from CSV text and creates missing parts, points and
// routes. Either every line is imported or none. It returns the number of
// loops.
func (s *Service) ImportLoops(actor string, text string) (int, error) {
	r := csv.NewReader(bytes.NewReader([]byte(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff"))))
	first, _, _ := strings.Cut(text, "\n")
	for _, sep := range []rune{'\t', ';'} { // copied from a spreadsheet, or a European export
		if strings.Count(first, string(sep)) >= len(ImportColumns)-1 {
			r.Comma = sep
		}
	}
	r.FieldsPerRecord, r.TrimLeadingSpace = -1, r.Comma != '\t'
	added := 0
	err := s.db.Update(func(tx *store.Tx) error {
		for {
			rec, err := r.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fault.Invalid("csv", "The text is not valid CSV: %v", err)
			}
			line, _ := r.FieldPos(0)
			if strings.EqualFold(strings.TrimSpace(rec[0]), ImportColumns[0]) {
				continue
			}
			if len(rec) != len(ImportColumns) {
				return fault.Invalid("csv", "Line %d has %d columns, but %d are needed.", line, len(rec), len(ImportColumns))
			}
			if err := s.importLine(tx, actor, rec); err != nil {
				if f, ok := fault.As(err); ok {
					return fault.Invalid("csv", "Line %d: %s", line, f.Message)
				}
				return err
			}
			added++
		}
		if added == 0 {
			return fault.Invalid("csv", "There is no line to import.")
		}
		return nil
	})
	return added, err
}

func (s *Service) importLine(tx *store.Tx, actor string, rec []string) error {
	for i := range rec {
		rec[i] = strings.TrimSpace(rec[i])
		if len(rec[i]) > 120 {
			return fault.Invalid("", "%s is longer than 120 characters.", ImportColumns[i])
		}
	}
	for _, i := range []int{0, 1, 3, 5, 6, 7} {
		if rec[i] == "" {
			return fault.Invalid("", "%s is empty.", ImportColumns[i])
		}
	}
	number := func(i int) (float64, error) {
		v, err := strconv.ParseFloat(rec[i], 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 1e6 {
			return 0, fault.Invalid("", "%s must be a number from 0 to 1000000, with a point as decimal sign.", ImportColumns[i])
		}
		return v, nil
	}
	var nums [6]float64
	for k, i := range []int{9, 10, 11, 12, 14} {
		v, err := number(i)
		if err != nil {
			return err
		}
		nums[k] = v
	}
	if nums[0] != math.Trunc(nums[0]) || nums[4] != math.Trunc(nums[4]) {
		return fault.Invalid("", "qty and cards must be whole numbers.")
	}
	part, found := s.parts.First(tx, func(p Part) bool { return p.Number == code(rec[0]) })
	if !found {
		unit := rec[2]
		if unit == "" {
			unit = "pcs"
		}
		part = Part{Number: code(rec[0]), Description: rec[1], Unit: unit, Active: true}
		if err := s.parts.Insert(tx, &part); err != nil {
			return err
		}
	}
	route, found := s.routes.First(tx, func(r Route) bool { return code(r.Name) == code(rec[6]) })
	if !found {
		route = Route{Name: rec[6], IntervalMin: 60, Active: true}
		if err := s.routes.Insert(tx, &route); err != nil {
			return err
		}
	}
	point, found := s.points.First(tx, func(p Point) bool { return p.Code == code(rec[3]) })
	if !found {
		stop := s.points.Count(tx, func(p Point) bool { return p.RouteID == route.ID }) + 1
		point = Point{Code: code(rec[3]), Name: rec[4], Line: rec[5], RouteID: route.ID, Stop: int64(stop), Active: true}
		if err := s.points.Insert(tx, &point); err != nil {
			return err
		}
	} else if point.RouteID != route.ID {
		return fault.Invalid("", "%s is on another route already.", point.Code)
	}
	l := Loop{
		PartID: part.ID, PointID: point.ID, Source: rec[7], Container: rec[8], Qty: int64(nums[0]), DailyDemand: nums[1],
		LeadHours: nums[2], Safety: nums[3], Trigger: strings.ToLower(rec[13]), Note: "Imported",
	}
	if l.Trigger == "" {
		l.Trigger = TriggerEmpty
	}
	if l.LeadHours > MaxLeadHours || l.Safety > MaxSafety {
		return fault.Invalid("", "lead_hours can be at most %d and safety_pct at most %d.", MaxLeadHours, MaxSafety)
	}
	if err := s.createLoop(tx, actor, &l); err != nil {
		return err
	}
	if nums[4] == 0 {
		return nil
	}
	return s.issueCards(tx, actor, l, int64(nums[4]), true)
}

// Limits for the numbers of a loop.
const (
	MaxLeadHours = 1000
	MaxSafety    = 500
)
