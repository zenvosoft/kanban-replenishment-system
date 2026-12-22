package handlers

import (
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
)

var loopStates = []web.Option{
	{Value: "trouble", Label: "Needs attention"},
	{Value: domain.StateEmpty, Label: "Line empty"},
	{Value: domain.StateLate, Label: "Refill late"},
	{Value: domain.StateRisk, Label: "Runs out before refill"},
	{Value: domain.StateCheck, Label: "Check the rack"},
	{Value: domain.StateRefill, Label: "Refill running"},
	{Value: domain.StateOK, Label: "Full"},
	{Value: domain.StateNone, Label: "No cards"},
	{Value: domain.StatePaused, Label: "Paused"},
}

var triggers = []web.Option{
	{Value: domain.TriggerEmpty, Label: "When the bin is empty"},
	{Value: domain.TriggerFirst, Label: "When the first piece is taken"},
}

type loopListPage struct {
	F      *web.Form
	Rows   []domain.LoopRow
	Pager  web.Pager
	States []web.Option
	Routes []web.Option
	Export string
}

func (s *server) loops(c *web.Ctx) ([]domain.LoopRow, error) {
	return s.svc.Loops(c.Query("q"), c.Query("state"), queryID(c, "route"))
}

func (s *server) loopList(c *web.Ctx) error {
	rows, err := s.loops(c)
	if err != nil {
		return err
	}
	d := loopListPage{States: loopStates, Export: exportLink(c, "/loops/export.csv")}
	d.F = web.NewForm(map[string]string{"q": c.Query("q"), "state": c.Query("state"), "route": c.Query("route")})
	if d.Routes, err = s.routeOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("loops", "Kanban loops", d)
}

func (s *server) loopExport(c *web.Ctx) error {
	rows, err := s.loops(c)
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{
			r.Part.Number, r.Part.Description, r.Part.Unit, r.Point.Code, r.Point.Name, r.Point.Line, r.Route.Name, r.Source, r.Container,
			whole(r.Qty), web.FormatFloat(r.DailyDemand), web.FormatFloat(r.LeadHours), web.FormatFloat(r.Safety), r.Trigger,
			strconv.Itoa(r.Issued), whole(r.Needed), strconv.Itoa(r.FullNow), r.StateText(), stamp(r.RunOut),
		})
	}
	header := append(append([]string{}, domain.ImportColumns...), "cards_needed", "full_at_line", "state", "run_out_utc")
	return c.CSV("kanban-loops.csv", header, out)
}

type loopFormPage struct {
	recordForm
	Triggers []web.Option
	Parts    []web.Option
	Points   []web.Option
	Loop     domain.LoopView // when editing
}

func (s *server) loopForm(f *web.Form, id int64) (loopFormPage, error) {
	d := loopFormPage{Triggers: triggers}
	d.recordForm = recordForm{F: f, New: true, Title: "Add kanban loop", Action: "/loops/new", Back: "/loops"}
	if id != 0 {
		d.recordForm = recordForm{F: f, Title: "Edit kanban loop", Action: path("/loops/%d/edit", id), Back: path("/loops/%d", id)}
		var err error
		d.Loop, err = s.svc.LoopByID(id)
		return d, err
	}
	parts, err := s.svc.Parts("", true)
	if err != nil {
		return d, err
	}
	points, err := s.svc.Points("", 0, true)
	d.Parts = options(parts, func(p domain.PartRow) (int64, string) { return p.ID, p.Label() })
	d.Points = options(points, func(p domain.PointRow) (int64, string) { return p.ID, p.Label() + ", " + p.Line })
	return d, err
}

func readLoop(f *web.Form) domain.Loop {
	return domain.Loop{
		Source:      f.Text("source", "Address in the store", 60, true),
		Container:   f.Text("container", "Container", 60, false),
		Qty:         f.Int("qty", "Pieces per container", 1, maxQty, true),
		DailyDemand: f.Float("daily_demand", "Demand per working day", 0, maxQty, true),
		LeadHours:   f.Float("lead_hours", "Replenishment time", 0.05, domain.MaxLeadHours, true),
		Safety:      f.Float("safety", "Safety", 0, domain.MaxSafety, false),
		Trigger:     f.Choice("trigger", "Card goes back", triggers, true),
		Note:        f.Text("note", "Note", 300, false),
	}
}

func (s *server) loopNew(c *web.Ctx) error {
	d, err := s.loopForm(web.NewForm(map[string]string{
		"trigger": domain.TriggerEmpty, "safety": "20", "lead_hours": "4", "part_id": c.Query("part"), "point_id": c.Query("point"),
	}), 0)
	if err != nil {
		return err
	}
	return c.Render("loop_form", d.Title, d)
}

func (s *server) loopCreate(c *web.Ctx) error {
	f := c.Form()
	in := readLoop(f)
	in.PartID = f.ID("part_id", "Part", true)
	in.PointID = f.ID("point_id", "Point of use", true)
	if f.OK() {
		id, err := s.svc.CreateLoop(c.Actor(), in)
		if err == nil {
			return c.Redirect(path("/loops/%d", id), "ok", "Loop added. Now issue its cards.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.loopForm(f, 0)
	if err != nil {
		return err
	}
	return c.RenderInvalid("loop_form", d.Title, d)
}

func (s *server) loopEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := s.loopForm(nil, id)
	if err != nil {
		return err
	}
	l := d.Loop
	d.F = web.NewForm(map[string]string{
		"source": l.Source, "container": l.Container, "qty": whole(l.Qty), "daily_demand": web.FormatFloat(l.DailyDemand),
		"lead_hours": web.FormatFloat(l.LeadHours), "safety": web.FormatFloat(l.Safety), "trigger": l.Trigger,
		"note": l.Note, "active": web.Checked(l.Active),
	})
	return c.Render("loop_form", d.Title, d)
}

func (s *server) loopUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	in := readLoop(f)
	in.Active = f.Bool("active")
	if f.OK() {
		err := s.svc.UpdateLoop(c.Actor(), id, in)
		if err == nil {
			return c.Redirect(path("/loops/%d", id), "ok", "Loop saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.loopForm(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("loop_form", d.Title, d)
}

type loopPage struct {
	domain.LoopView
	Missing int64 // cards to issue to reach the calculated number
	Hours   float64
	Current []domain.CardRow
	Ended   []domain.CardRow
}

func (s *server) loopView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.LoopByID(id)
	if err != nil {
		return err
	}
	cal, err := s.svc.Calendar()
	if err != nil {
		return err
	}
	d := loopPage{LoopView: v, Missing: max(1, v.Needed-int64(v.Issued)), Hours: cal.Hours}
	for _, k := range v.Cards {
		if k.Status == domain.CardActive {
			d.Current = append(d.Current, k)
		} else {
			d.Ended = append(d.Ended, k)
		}
	}
	return c.Render("loop", v.Part.Number+" at "+v.Point.Code, d)
}

func (s *server) loopIssueCards(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	n := f.Int("count", "Number of cards", 1, 50, true)
	start := f.Choice("start", "Containers", []web.Option{{Value: "full"}, {Value: "empty"}}, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.IssueCards(c.Actor(), id, n, start == "full"); err != nil {
		return err
	}
	return c.Redirect(path("/loops/%d", id), "ok", fmt.Sprintf("%d card(s) issued. Print them now.", n))
}

// printCard is a card with its bar code.
type printCard struct {
	domain.CardRow
	Bars template.HTML
}

type printPage struct {
	domain.LoopRow
	Cards []printCard
}

func (s *server) loopPrint(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.LoopByID(id)
	if err != nil {
		return err
	}
	d := printPage{LoopRow: v.LoopRow}
	for _, k := range v.Cards {
		if k.Status != domain.CardActive {
			continue
		}
		bars, err := code39(k.Code())
		if err != nil {
			return err
		}
		d.Cards = append(d.Cards, printCard{CardRow: k, Bars: bars})
	}
	return c.Render("cards_print", "Print cards", d)
}

func (s *server) loopPrinted(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := s.svc.MarkPrinted(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect(path("/loops/%d", id), "ok", "Cards marked as printed. Destroy the old ones.")
}

func (s *server) importForm(c *web.Ctx) error {
	return c.Render("loop_import", "Import loops", web.NewForm(nil))
}

func (s *server) importLoops(c *web.Ctx) error {
	f := c.Form()
	text := f.Text("csv", "Text", 2_000_000, true)
	if f.OK() {
		n, err := s.svc.ImportLoops(c.Actor(), text)
		if err == nil {
			return c.Redirect("/loops", "ok", fmt.Sprintf("%d loop(s) imported.", n))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("loop_import", "Import loops", f)
}

// code39Bars holds the characters that card numbers use. Each pattern lists
// nine elements, bar and space in turn; 1 is a wide element.
var code39Bars = map[rune]string{
	'0': "000110100", '1': "100100001", '2': "001100001", '3': "101100000", '4': "000110001",
	'5': "100110000", '6': "001110000", '7': "000100101", '8': "100100100", '9': "001100100",
	'K': "100000011", '-': "010000101", '*': "010010100",
}

// code39 draws a card number as a Code 39 bar code. Wide elements are three
// times as wide as narrow ones, with a quiet zone of ten on both sides.
func code39(text string) (template.HTML, error) {
	const narrow, wide, quiet, height = 1, 3, 10, 40
	var bars strings.Builder
	x := quiet
	for _, r := range "*" + text + "*" {
		pattern, ok := code39Bars[r]
		if !ok {
			return "", fault.Invalid("", "The character %q cannot be printed as a bar code.", r)
		}
		for i, e := range pattern {
			w := narrow
			if e == '1' {
				w = wide
			}
			if i%2 == 0 {
				fmt.Fprintf(&bars, `<rect x="%d" y="0" width="%d" height="%d"/>`, x, w, height)
			}
			x += w
		}
		x += narrow // gap between characters
	}
	x += quiet - narrow
	return template.HTML(fmt.Sprintf(`<svg class="barcode" viewBox="0 0 %d %d" preserveAspectRatio="none" shape-rendering="crispEdges" role="img" aria-label="Bar code %s">%s</svg>`,
		x, height, template.HTMLEscapeString(text), bars.String())), nil
}
