package handlers

import (
	"strconv"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
)

var perfGroups = []web.Option{
	{Value: domain.ByRoute, Label: "Route"},
	{Value: domain.ByPoint, Label: "Point of use"},
	{Value: domain.ByPart, Label: "Part"},
	{Value: domain.BySource, Label: "Address in the store"},
}

type perfPage struct {
	F      *web.Form
	By     string
	Rows   []domain.PerfRow
	Pager  web.Pager
	Groups []web.Option
	Empty  []web.Point
	Export string
}

func perfGroup(c *web.Ctx) web.Option {
	for _, g := range perfGroups {
		if g.Value == c.Query("by") {
			return g
		}
	}
	return perfGroups[0]
}

func (s *server) performance(c *web.Ctx) error {
	from, to := period(c)
	by := perfGroup(c)
	rows, err := s.svc.Performance(by.Value, from, dayAfter(to))
	if err != nil {
		return err
	}
	d := perfPage{By: by.Label, Groups: perfGroups, Export: exportLink(c, "/reports/performance/export.csv")}
	d.F = web.NewForm(map[string]string{"by": by.Value, "from": web.FormatDate(from), "to": web.FormatDate(to)})
	for _, r := range rows {
		if r.EmptyFor > 0 && len(d.Empty) < 10 {
			d.Empty = append(d.Empty, web.Point{Label: r.Name, Value: r.EmptyFor.Hours(), Text: web.Duration(r.EmptyFor)})
		}
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("performance", "Performance", d)
}

func (s *server) performanceExport(c *web.Ctx) error {
	from, to := period(c)
	by := perfGroup(c)
	rows, err := s.svc.Performance(by.Value, from, dayAfter(to))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{
			r.Name, strconv.Itoa(r.Signals), strconv.Itoa(r.Delivered), strconv.Itoa(r.OnTime), decimals(r.OnTimeRate(), 1),
			decimals(r.Average.Hours(), 2), decimals(r.Slowest.Hours(), 2), strconv.Itoa(r.Short), strconv.Itoa(r.Empties), decimals(r.EmptyFor.Hours(), 2),
		})
	}
	return c.CSV("kanban-performance.csv", []string{
		by.Value, "signals", "delivered", "on_time", "on_time_pct", "average_hours", "slowest_hours", "store_short", "line_empty", "line_empty_hours",
	}, out)
}

var sizingWeeks = []web.Option{
	{Value: "2", Label: "2 weeks"},
	{Value: "4", Label: "4 weeks"},
	{Value: "8", Label: "8 weeks"},
	{Value: "13", Label: "13 weeks"},
}

type sizingPage struct {
	F      *web.Form
	Rows   []domain.SizingRow
	Pager  web.Pager
	Weeks  []web.Option
	Export string
}

// weeks reads the period of the card count review; the default is four weeks.
func weeks(c *web.Ctx) (string, time.Time) {
	value := "4"
	for _, o := range sizingWeeks {
		if o.Value == c.Query("weeks") {
			value = o.Value
		}
	}
	n, _ := strconv.Atoi(value)
	return value, domain.Today().AddDate(0, 0, -7*n)
}

func (s *server) sizing(c *web.Ctx) error {
	value, from := weeks(c)
	rows, err := s.svc.Sizing(from)
	if err != nil {
		return err
	}
	d := sizingPage{F: web.NewForm(map[string]string{"weeks": value}), Weeks: sizingWeeks, Export: exportLink(c, "/reports/sizing/export.csv")}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("sizing", "Card count review", d)
}

func (s *server) sizingExport(c *web.Ctx) error {
	_, from := weeks(c)
	rows, err := s.svc.Sizing(from)
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		suggest := ""
		if r.Suggest > 0 {
			suggest = whole(r.Suggest)
		}
		out = append(out, []string{
			r.Part.Number, r.Point.Code, strconv.Itoa(r.Issued), whole(r.Needed), strconv.Itoa(r.Cycles), web.FormatFloat(r.DailyDemand),
			decimals(r.RealDay, 1), web.FormatFloat(r.LeadHours), decimals(r.RealLead, 2), suggest, r.Verdict(),
		})
	}
	return c.CSV("kanban-card-review.csv", []string{
		"part", "point", "cards", "cards_planned", "signals", "planned_per_day", "used_per_day", "planned_lead_hours", "real_lead_hours_p90", "cards_suggested", "verdict",
	}, out)
}

type cardCheckPage struct {
	Rows  []domain.CardCheck
	Pager web.Pager
}

func (s *server) cardCheck(c *web.Ctx) error {
	rows, err := s.svc.CardChecks()
	if err != nil {
		return err
	}
	var d cardCheckPage
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("card_check", "Card check", d)
}
