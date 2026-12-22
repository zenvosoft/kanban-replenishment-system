package domain

import (
	"fmt"
	"sort"

	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
)

// PartRow is a part with the number of its loops.
type PartRow struct {
	Part
	Loops int // active loops
}

// Parts searches the parts by number.
func (s *Service) Parts(q string, activeOnly bool) ([]PartRow, error) {
	var out []PartRow
	err := s.db.View(func(tx *store.Tx) error {
		loops := make(map[int64]int)
		for _, l := range s.loops.List(tx, func(l Loop) bool { return l.Active }) {
			loops[l.PartID]++
		}
		for _, p := range s.parts.List(tx, func(p Part) bool { return (p.Active || !activeOnly) && has(p.Label(), q) }) {
			out = append(out, PartRow{Part: p, Loops: loops[p.ID]})
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Number < out[b].Number })
	return out, err
}

// PartByID returns one part.
func (s *Service) PartByID(id int64) (Part, error) {
	var p Part
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		p, err = s.parts.Get(tx, id)
		return err
	})
	return p, err
}

// SavePart adds a part (id 0) or changes one.
func (s *Service) SavePart(actor string, id int64, in Part) error {
	in.Number = code(in.Number)
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.parts.First(tx, func(p Part) bool { return p.Number == in.Number && p.ID != id }); dup {
			return fault.Invalid("number", "There is already a part %s.", in.Number)
		}
		if id == 0 {
			in.Active = true
			if err := s.parts.Insert(tx, &in); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "created", "part", in.ID, in.Label())
		}
		p, err := s.parts.Get(tx, id)
		if err != nil {
			return err
		}
		if p.Active && !in.Active {
			if n := s.loops.Count(tx, func(l Loop) bool { return l.PartID == id && l.Active }); n > 0 {
				return fault.Invalid("active", "This part still has %d active kanban loop(s). Pause them first.", n)
			}
		}
		if p.Label() != in.Label() || p.Unit != in.Unit {
			if err := s.outdateCards(tx, func(l Loop) bool { return l.PartID == id }); err != nil {
				return err
			}
		}
		p.Number, p.Description, p.Unit, p.Active = in.Number, in.Description, in.Unit, in.Active
		if err := s.parts.Update(tx, &p); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "part", id, fmt.Sprintf("%s, active %t", p.Label(), p.Active))
	})
}

// outdateCards raises the revision of loops whose cards now show old text.
func (s *Service) outdateCards(tx *store.Tx, which func(Loop) bool) error {
	for _, l := range s.loops.List(tx, which) {
		l.Rev++
		if err := s.loops.Update(tx, &l); err != nil {
			return err
		}
	}
	return nil
}

// RouteRow is a route with its number of stops.
type RouteRow struct {
	Route
	Points int
}

// Routes lists the routes by name.
func (s *Service) Routes(activeOnly bool) ([]RouteRow, error) {
	var out []RouteRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, r := range s.routes.List(tx, func(r Route) bool { return r.Active || !activeOnly }) {
			n := s.points.Count(tx, func(p Point) bool { return p.RouteID == r.ID && p.Active })
			out = append(out, RouteRow{Route: r, Points: n})
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, err
}

// RouteByID returns one route.
func (s *Service) RouteByID(id int64) (Route, error) {
	var r Route
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		r, err = s.routes.Get(tx, id)
		return err
	})
	return r, err
}

// SaveRoute adds a route (id 0) or changes one.
func (s *Service) SaveRoute(actor string, id int64, in Route) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.routes.First(tx, func(r Route) bool { return code(r.Name) == code(in.Name) && r.ID != id }); dup {
			return fault.Invalid("name", "There is already a route with this name.")
		}
		if id == 0 {
			in.Active = true
			if err := s.routes.Insert(tx, &in); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "created", "route", in.ID, in.Name)
		}
		r, err := s.routes.Get(tx, id)
		if err != nil {
			return err
		}
		if r.Active && !in.Active {
			if n := s.points.Count(tx, func(p Point) bool { return p.RouteID == id && p.Active }); n > 0 {
				return fault.Invalid("active", "%d point(s) of use are still on this route. Move them to another route first.", n)
			}
		}
		r.Name, r.IntervalMin, r.Note, r.Active = in.Name, in.IntervalMin, in.Note, in.Active
		if err := s.routes.Update(tx, &r); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "route", id, fmt.Sprintf("%s, every %d min, active %t", r.Name, r.IntervalMin, r.Active))
	})
}

// PointRow is a point of use with its route and the worst state of its loops.
type PointRow struct {
	Point
	Route   Route
	Loops   int
	Trouble int // loops that are empty, late or about to run out
}

// Points searches the points of use by line and stop.
func (s *Service) Points(q string, routeID int64, activeOnly bool) ([]PointRow, error) {
	var out []PointRow
	err := s.db.View(func(tx *store.Tx) error {
		loops, trouble := make(map[int64]int), make(map[int64]int)
		for _, l := range s.loopRows(tx, func(l Loop) bool { return l.Active }) {
			loops[l.PointID]++
			if l.Trouble() {
				trouble[l.PointID]++
			}
		}
		for _, p := range s.points.List(tx, func(p Point) bool {
			return (p.Active || !activeOnly) && (routeID == 0 || p.RouteID == routeID) && has(p.Label()+" "+p.Line, q)
		}) {
			row := PointRow{Point: p, Loops: loops[p.ID], Trouble: trouble[p.ID]}
			row.Route, _ = s.routes.Get(tx, p.RouteID)
			out = append(out, row)
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Line != out[b].Line {
			return out[a].Line < out[b].Line
		}
		return out[a].Code < out[b].Code
	})
	return out, err
}

// PointView is the page of one point of use.
type PointView struct {
	Point
	Route Route
	Rack  []LoopView
}

// PointByID returns a point of use with its active loops and their cards.
func (s *Service) PointByID(id int64) (PointView, error) {
	var v PointView
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if v.Point, err = s.points.Get(tx, id); err != nil {
			return err
		}
		v.Route, _ = s.routes.Get(tx, v.RouteID)
		for _, l := range s.loopRows(tx, func(l Loop) bool { return l.PointID == id && l.Active }) {
			v.Rack = append(v.Rack, LoopView{LoopRow: l, Cards: s.cardRows(tx, func(c Card) bool {
				return c.LoopID == l.ID && c.Status == CardActive
			})})
		}
		return nil
	})
	return v, err
}

// SavePoint adds a point of use (id 0) or changes one.
func (s *Service) SavePoint(actor string, id int64, in Point) (int64, error) {
	in.Code = code(in.Code)
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.points.First(tx, func(p Point) bool { return p.Code == in.Code && p.ID != id }); dup {
			return fault.Invalid("code", "There is already a point of use %s.", in.Code)
		}
		r, err := s.routes.Get(tx, in.RouteID)
		if err != nil || !r.Active {
			return fault.Invalid("route_id", "Choose a route that is in use.")
		}
		if id == 0 {
			in.Active = true
			if err := s.points.Insert(tx, &in); err != nil {
				return err
			}
			id = in.ID
			return s.audit.Add(tx, actor, "created", "point", id, in.Label())
		}
		p, err := s.points.Get(tx, id)
		if err != nil {
			return err
		}
		if p.Active && !in.Active {
			if n := s.loops.Count(tx, func(l Loop) bool { return l.PointID == id && l.Active }); n > 0 {
				return fault.Invalid("active", "This point still has %d active kanban loop(s). Pause them first.", n)
			}
		}
		if p.Label() != in.Label() || p.Line != in.Line || p.RouteID != in.RouteID {
			if err := s.outdateCards(tx, func(l Loop) bool { return l.PointID == id }); err != nil {
				return err
			}
		}
		p.Code, p.Name, p.Line, p.RouteID, p.Stop, p.Active = in.Code, in.Name, in.Line, in.RouteID, in.Stop, in.Active
		if err := s.points.Update(tx, &p); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "point", id, fmt.Sprintf("%s, route %s, stop %d, active %t", p.Label(), r.Name, p.Stop, p.Active))
	})
	return id, err
}
