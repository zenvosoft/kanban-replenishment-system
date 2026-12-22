package handlers

import (
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
)

type apiLoop struct {
	ID          int64   `json:"id"`
	Part        string  `json:"part"`
	Description string  `json:"description"`
	Point       string  `json:"point"`
	Line        string  `json:"line"`
	Source      string  `json:"source"`
	Qty         int64   `json:"qty"`
	Cards       int     `json:"cards"`
	CardsNeeded int64   `json:"cards_needed"`
	FullAtLine  int     `json:"full_at_line"`
	State       string  `json:"state"`
	RunOut      string  `json:"run_out,omitempty"`
	DailyDemand float64 `json:"daily_demand"`
}

// apiLoops lists the loops. Filters: q, state and route (ID).
func (s *server) apiLoops(c *web.Ctx) error {
	rows, err := s.loops(c)
	if err != nil {
		return err
	}
	out := make([]apiLoop, 0, len(rows))
	for _, r := range rows {
		out = append(out, apiLoop{
			ID: r.ID, Part: r.Part.Number, Description: r.Part.Description, Point: r.Point.Code, Line: r.Point.Line, Source: r.Source,
			Qty: r.Qty, Cards: r.Issued, CardsNeeded: r.Needed, FullAtLine: r.FullNow, State: r.State, RunOut: stamp(r.RunOut), DailyDemand: r.DailyDemand,
		})
	}
	return c.JSON(200, map[string]any{"loops": out})
}

type apiSignal struct {
	ID          int64  `json:"id"`
	Ref         string `json:"ref,omitempty"`
	Card        string `json:"card"`
	Part        string `json:"part"`
	Point       string `json:"point"`
	Route       string `json:"route"`
	Source      string `json:"source"`
	Qty         int64  `json:"qty"`
	Status      string `json:"status"`
	LineEmpty   bool   `json:"line_empty"`
	Late        bool   `json:"late"`
	SignalledAt string `json:"signalled_at"`
	DueAt       string `json:"due_at"`
	DeliveredAt string `json:"delivered_at,omitempty"`
	ShortReason string `json:"short_reason,omitempty"`
}

func signalJSON(r domain.SignalRow) apiSignal {
	x := apiSignal{
		ID: r.ID, Ref: r.Ref, Card: r.Card.Code(), Part: r.Part.Number, Point: r.Point.Code, Route: r.Route.Name, Source: r.Loop.Source,
		Qty: r.Qty, Status: r.Status, LineEmpty: r.LineEmpty, Late: r.Late(), SignalledAt: stamp(r.At), DueAt: stamp(r.Due), DeliveredAt: stamp(r.DeliveredAt),
	}
	if r.Status == domain.SignalShort {
		x.ShortReason = r.ShortReason
	}
	return x
}

// apiPullList lists what has to be picked, the most urgent first. Filter:
// route (ID).
func (s *server) apiPullList(c *web.Ctx) error {
	rows, err := s.svc.PullList(queryID(c, "route"))
	if err != nil {
		return err
	}
	out := make([]apiSignal, 0, len(rows))
	for _, r := range rows {
		out = append(out, signalJSON(r))
	}
	return c.JSON(200, map[string]any{"signals": out})
}

func (s *server) sendSignal(c *web.Ctx, status int, id int64) error {
	v, err := s.svc.SignalByID(id)
	if err != nil {
		return err
	}
	return c.JSON(status, signalJSON(v.SignalRow))
}

func (s *server) apiSignalView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.sendSignal(c, 200, id)
}

// apiSignal books an empty container, e.g. from a button or a weight sensor.
// It answers 201 for a new signal and 200 when nothing new was booked.
func (s *server) apiSignal(c *web.Ctx) error {
	var in struct {
		Card string `json:"card"`
		At   string `json:"at"`
		Ref  string `json:"ref"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len(in.Card) > 30 || len(in.Ref) > 100 {
		return fault.Invalid("", "card can have 30 and ref 100 characters.")
	}
	var at time.Time
	if in.At != "" {
		var err error
		if at, err = time.Parse(time.RFC3339, in.At); err != nil {
			return fault.Invalid("at", "Send at as RFC 3339, e.g. 2026-06-01T08:30:00Z.")
		}
	}
	x, repeated, err := s.svc.TriggerFromSystem(c.Actor(), in.Card, at, in.Ref)
	if err != nil {
		return err
	}
	if repeated {
		return s.sendSignal(c, 200, x.ID)
	}
	return s.sendSignal(c, 201, x.ID)
}

// apiScan books one step from a handheld scanner.
func (s *server) apiScan(c *web.Ctx) error {
	var in struct {
		Card string `json:"card"`
		Step string `json:"step"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.Step != domain.ScanEmpty && in.Step != domain.ScanPick && in.Step != domain.ScanDeliver {
		return fault.Invalid("step", "step must be empty, pick or deliver.")
	}
	if len(in.Card) > 30 {
		return fault.Invalid("card", "card can have at most 30 characters.")
	}
	text, err := s.svc.Scan(c.Actor(), in.Step, in.Card)
	if err != nil {
		return err
	}
	return c.JSON(200, map[string]string{"message": text})
}
