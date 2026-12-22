package domain

import (
	"math"
	"sort"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
)

// RouteLoad is the waiting work of one route.
type RouteLoad struct {
	Route   Route
	Waiting int
	OnCart  int
	Late    int
	NextDue time.Time
}

// Dashboard is the summary for the first page.
type Dashboard struct {
	Loops   int
	Empty   int
	Late    int
	Risk    int
	Check   int
	Waiting int
	Short   int
	Trouble []LoopRow // worst first
	Routes  []RouteLoad
}

// DashboardData collects the summary.
func (s *Service) DashboardData() (Dashboard, error) {
	var d Dashboard
	err := s.db.View(func(tx *store.Tx) error {
		for _, l := range s.loopRows(tx, func(l Loop) bool { return l.Active }) {
			d.Loops++
			switch l.State {
			case StateEmpty:
				d.Empty++
			case StateLate:
				d.Late++
			case StateRisk:
				d.Risk++
			case StateCheck:
				d.Check++
			}
			if l.Trouble() {
				d.Trouble = append(d.Trouble, l)
			}
		}
		loads := make(map[int64]*RouteLoad)
		for _, r := range s.signalRows(tx, Signal.Running) {
			load := loads[r.Route.ID]
			if load == nil {
				load = &RouteLoad{Route: r.Route}
				loads[r.Route.ID] = load
			}
			if r.Waiting() {
				d.Waiting++
				load.Waiting++
				if load.NextDue.IsZero() || r.Due.Before(load.NextDue) {
					load.NextDue = r.Due
				}
			} else {
				load.OnCart++
			}
			if r.Status == SignalShort {
				d.Short++
			}
			if r.Late() {
				load.Late++
			}
		}
		for _, load := range loads {
			d.Routes = append(d.Routes, *load)
		}
		return nil
	})
	rank := map[string]int{StateEmpty: 0, StateLate: 1, StateRisk: 2, StateCheck: 3}
	sort.SliceStable(d.Trouble, func(a, b int) bool { return rank[d.Trouble[a].State] < rank[d.Trouble[b].State] })
	sort.Slice(d.Routes, func(a, b int) bool { return d.Routes[a].Route.Name < d.Routes[b].Route.Name })
	return d, err
}

// Performance groupings.
const (
	ByRoute  = "route"
	ByPoint  = "point"
	ByPart   = "part"
	BySource = "source"
)

// PerfRow is the replenishment performance of one group.
type PerfRow struct {
	Name      string
	Signals   int
	Delivered int
	OnTime    int
	Short     int           // signals the store could not fill at once
	Average   time.Duration // working time from signal to delivery
	Slowest   time.Duration
	Empties   int           // times the line stood without a full container
	EmptyFor  time.Duration // working time without a full container
	total     time.Duration
}

// OnTimeRate is on time / delivered x 100, or 0 when nothing was delivered.
func (p PerfRow) OnTimeRate() float64 {
	if p.Delivered == 0 {
		return 0
	}
	return float64(p.OnTime) / float64(p.Delivered) * 100
}

// Performance sums the refills signalled with from <= time < to. Cancelled
// signals do not count. Empty times are cut to the period.
func (s *Service) Performance(by string, from, to time.Time) ([]PerfRow, error) {
	groups := make(map[string]*PerfRow)
	name := func(route Route, point Point, part Part, l Loop) string {
		switch by {
		case ByPoint:
			return point.Label()
		case ByPart:
			return part.Label()
		case BySource:
			return l.Source
		}
		return route.Name
	}
	group := func(n string) *PerfRow {
		if groups[n] == nil {
			groups[n] = &PerfRow{Name: n}
		}
		return groups[n]
	}
	err := s.db.View(func(tx *store.Tx) error {
		cal := s.calendar(tx)
		for _, r := range s.signalRows(tx, func(x Signal) bool {
			return x.Status != SignalCancelled && !x.At.Before(from) && x.At.Before(to)
		}) {
			g := group(name(r.Route, r.Point, r.Part, r.Loop))
			g.Signals++
			if r.WasShort {
				g.Short++
			}
			if r.Status == SignalDelivered {
				g.Delivered++
				g.total += r.Took
				g.Slowest = max(g.Slowest, r.Took)
				if !r.Late() {
					g.OnTime++
				}
			}
		}
		for _, v := range s.starvations.List(tx, nil) {
			end := v.EndAt
			if end.IsZero() {
				end = time.Now()
			}
			if !v.StartAt.Before(to) || end.Before(from) {
				continue
			}
			l, err := s.loops.Get(tx, v.LoopID)
			if err != nil {
				return err
			}
			part, _ := s.parts.Get(tx, l.PartID)
			point, _ := s.points.Get(tx, l.PointID)
			route, _ := s.routes.Get(tx, point.RouteID)
			g := group(name(route, point, part, l))
			g.Empties++
			start := v.StartAt
			if start.Before(from) {
				start = from
			}
			if end.After(to) {
				end = to
			}
			g.EmptyFor += cal.Between(start, end)
		}
		return nil
	})
	out := make([]PerfRow, 0, len(groups))
	for _, g := range groups {
		if g.Delivered > 0 {
			g.Average = g.total / time.Duration(g.Delivered)
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].EmptyFor != out[b].EmptyFor {
			return out[a].EmptyFor > out[b].EmptyFor
		}
		return out[a].Name < out[b].Name
	})
	return out, err
}

// What is needed before a card count is judged.
const (
	minCycles   = 5
	minWorkDays = 5
)

// SizingRow compares the cards in a loop with what the last weeks would have
// needed.
type SizingRow struct {
	LoopRow
	Cycles   int     // signals in the period
	WorkDays float64 // working days observed
	RealDay  float64 // pieces used per working day
	RealLead float64 // working hours that 9 of 10 refills did not exceed
	Suggest  int64   // cards by the formula with the real figures; 0 = too few data
}

// Change is how many cards should be added (or removed, if negative).
func (r SizingRow) Change() int64 {
	if r.Suggest == 0 {
		return 0
	}
	return r.Suggest - int64(r.Issued)
}

// Verdict is the result in words.
func (r SizingRow) Verdict() string {
	switch d := r.Change(); {
	case r.Suggest == 0:
		return "Not enough data"
	case d > 0:
		return "Add cards"
	case d < 0:
		return "Remove cards"
	}
	return "Fits"
}

// VerdictKind is the badge colour.
func (r SizingRow) VerdictKind() string {
	switch r.Verdict() {
	case "Add cards":
		return "bad"
	case "Remove cards":
		return "warn"
	case "Fits":
		return "good"
	}
	return "muted"
}

// percentile90 is the nearest-rank 90th percentile, or 0 for an empty list.
func percentile90(list []time.Duration) time.Duration {
	if len(list) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), list...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a] < sorted[b] })
	return sorted[int(math.Ceil(float64(len(sorted))*0.9))-1]
}

// Sizing checks the number of cards against real use from the given time until
// now. Loops with fewer than five signals, five deliveries or five working
// days are listed without a verdict.
func (s *Service) Sizing(from time.Time) ([]SizingRow, error) {
	var out []SizingRow
	err := s.db.View(func(tx *store.Tx) error {
		cal := s.calendar(tx)
		now := time.Now()
		used, cycles := make(map[int64]int64), make(map[int64]int)
		begin := make(map[int64]time.Time)
		leads := make(map[int64][]time.Duration)
		for _, x := range s.signals.List(tx, func(x Signal) bool { return x.Status != SignalCancelled && !x.At.Before(from) }) {
			if x.Used > 0 {
				used[x.LoopID] += x.Used
				cycles[x.LoopID]++
			}
			if x.Status == SignalDelivered {
				leads[x.LoopID] = append(leads[x.LoopID], cal.Between(x.At, x.DeliveredAt))
			}
			if t, seen := begin[x.LoopID]; !seen || x.At.Before(t) {
				begin[x.LoopID] = x.At
			}
		}
		for _, l := range s.loopRows(tx, func(l Loop) bool { return l.Active }) {
			r := SizingRow{LoopRow: l, Cycles: cycles[l.ID]}
			start := from
			if l.CreatedAt.After(from) { // a young loop is only judged for its own time
				start = l.CreatedAt
				if t, seen := begin[l.ID]; seen && t.Before(start) {
					start = t
				}
			}
			r.WorkDays = cal.WorkDays(cal.Between(start, now))
			if r.WorkDays > 0 {
				r.RealDay = float64(used[l.ID]) / r.WorkDays
			}
			r.RealLead = percentile90(leads[l.ID]).Hours()
			if r.Cycles >= minCycles && len(leads[l.ID]) >= minCycles && r.WorkDays >= minWorkDays {
				r.Suggest = Cards(r.RealDay, cal.Hours, r.RealLead, l.Safety, l.Qty, l.Trigger)
			}
			out = append(out, r)
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Change() > out[b].Change() })
	return out, err
}

// CardCheck is one card somebody should look for or print again.
type CardCheck struct {
	CardRow
	Loop    LoopRow
	Idle    float64 // working days since the last delivery, or since it was issued
	Expect  float64 // working days a full round of the loop takes at the planned demand
	Problem string
}

// CardChecks lists cards that have not moved for three times their normal
// round, which is how a lost card shows, and cards with outdated text.
//
//	normal round = cards x pieces per container / daily demand, in working days
func (s *Service) CardChecks() ([]CardCheck, error) {
	var out []CardCheck
	err := s.db.View(func(tx *store.Tx) error {
		cal := s.calendar(tx)
		for _, l := range s.loopRows(tx, func(l Loop) bool { return l.Active }) {
			for _, c := range s.cardRows(tx, func(c Card) bool { return c.LoopID == l.ID && c.Status == CardActive }) {
				k := CardCheck{CardRow: c, Loop: l}
				since := c.Since
				if since.IsZero() {
					since = c.CreatedAt
				}
				k.Idle = cal.WorkDays(cal.Between(since, time.Now()))
				if l.DailyDemand > 0 {
					k.Expect = float64(int64(l.Issued)*l.Qty) / l.DailyDemand
				}
				switch {
				case c.Full() && k.Expect > 0 && k.Idle > 3*max(k.Expect, 1):
					k.Problem = "Not moved, card may be lost"
				case c.Rev == 0:
					k.Problem = "Not printed"
				case c.Outdated():
					k.Problem = "Print again, text has changed"
				default:
					continue
				}
				out = append(out, k)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Problem < out[b].Problem })
	return out, err
}
