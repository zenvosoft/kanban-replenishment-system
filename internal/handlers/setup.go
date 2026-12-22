package handlers

import (
	"fmt"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
)

type partListPage struct {
	F     *web.Form
	Rows  []domain.PartRow
	Pager web.Pager
}

func (s *server) partList(c *web.Ctx) error {
	rows, err := s.svc.Parts(c.Query("q"), false)
	if err != nil {
		return err
	}
	d := partListPage{F: web.NewForm(map[string]string{"q": c.Query("q")})}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("parts", "Parts", d)
}

func partForm(f *web.Form, id int64) recordForm {
	if id == 0 {
		return recordForm{F: f, New: true, Title: "Add part", Action: "/parts/new", Back: "/parts"}
	}
	return recordForm{F: f, Title: "Edit part", Action: path("/parts/%d/edit", id), Back: "/parts"}
}

func (s *server) partNew(c *web.Ctx) error {
	return c.Render("part_form", "Add part", partForm(web.NewForm(map[string]string{"unit": "pcs"}), 0))
}

func (s *server) partCreate(c *web.Ctx) error { return s.partSave(c, 0) }

func (s *server) partEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.PartByID(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"number": p.Number, "description": p.Description, "unit": p.Unit, "active": web.Checked(p.Active)})
	return c.Render("part_form", "Edit part", partForm(f, id))
}

func (s *server) partUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.partSave(c, id)
}

func (s *server) partSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Part{
		Number:      f.Text("number", "Part number", 40, true),
		Description: f.Text("description", "Description", 120, true),
		Unit:        f.Text("unit", "Unit", 12, true),
		Active:      f.Bool("active"),
	}
	return saved(c, "part_form", partForm(f, id), "/parts", "Part saved.", func() error {
		return s.svc.SavePart(c.Actor(), id, in)
	})
}

func (s *server) routeList(c *web.Ctx) error {
	list, err := s.svc.Routes(false)
	if err != nil {
		return err
	}
	return c.Render("routes", "Routes", list)
}

func routeForm(f *web.Form, id int64) recordForm {
	if id == 0 {
		return recordForm{F: f, New: true, Title: "Add route", Action: "/routes/new", Back: "/routes"}
	}
	return recordForm{F: f, Title: "Edit route", Action: path("/routes/%d/edit", id), Back: "/routes"}
}

func (s *server) routeNew(c *web.Ctx) error {
	return c.Render("route_form", "Add route", routeForm(web.NewForm(map[string]string{"interval": "60"}), 0))
}

func (s *server) routeCreate(c *web.Ctx) error { return s.routeSave(c, 0) }

func (s *server) routeEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, err := s.svc.RouteByID(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"name": r.Name, "interval": whole(r.IntervalMin), "note": r.Note, "active": web.Checked(r.Active)})
	return c.Render("route_form", "Edit route", routeForm(f, id))
}

func (s *server) routeUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.routeSave(c, id)
}

func (s *server) routeSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Route{
		Name:        f.Text("name", "Name", 60, true),
		IntervalMin: f.Int("interval", "Minutes between rounds", 1, 10080, true),
		Note:        f.Text("note", "Note", 300, false),
		Active:      f.Bool("active"),
	}
	return saved(c, "route_form", routeForm(f, id), "/routes", "Route saved.", func() error {
		return s.svc.SaveRoute(c.Actor(), id, in)
	})
}

type pointListPage struct {
	F      *web.Form
	Rows   []domain.PointRow
	Pager  web.Pager
	Routes []web.Option
}

func (s *server) pointList(c *web.Ctx) error {
	rows, err := s.svc.Points(c.Query("q"), queryID(c, "route"), false)
	if err != nil {
		return err
	}
	d := pointListPage{F: web.NewForm(map[string]string{"q": c.Query("q"), "route": c.Query("route")})}
	if d.Routes, err = s.routeOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("points", "Points of use", d)
}

func (s *server) pointView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.PointByID(id)
	if err != nil {
		return err
	}
	return c.Render("point", v.Label(), v)
}

type pointFormPage struct {
	recordForm
	Routes []web.Option
}

func (s *server) pointForm(f *web.Form, id int64) (pointFormPage, error) {
	d := pointFormPage{recordForm: recordForm{F: f, New: true, Title: "Add point of use", Action: "/points/new", Back: "/points"}}
	if id != 0 {
		d.recordForm = recordForm{F: f, Title: "Edit point of use", Action: path("/points/%d/edit", id), Back: path("/points/%d", id)}
	}
	var err error
	d.Routes, err = s.routeOptions(true)
	return d, err
}

func (s *server) pointNew(c *web.Ctx) error {
	d, err := s.pointForm(web.NewForm(map[string]string{"stop": "1"}), 0)
	if err != nil {
		return err
	}
	return c.Render("point_form", d.Title, d)
}

func (s *server) pointCreate(c *web.Ctx) error { return s.pointSave(c, 0) }

func (s *server) pointEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.PointByID(id)
	if err != nil {
		return err
	}
	d, err := s.pointForm(web.NewForm(map[string]string{
		"code": p.Code, "name": p.Name, "line": p.Line, "route_id": web.IDString(p.RouteID), "stop": whole(p.Stop), "active": web.Checked(p.Active),
	}), id)
	if err != nil {
		return err
	}
	return c.Render("point_form", d.Title, d)
}

func (s *server) pointUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return s.pointSave(c, id)
}

func (s *server) pointSave(c *web.Ctx, id int64) error {
	f := c.Form()
	in := domain.Point{
		Code:    f.Text("code", "Code", 20, true),
		Name:    f.Text("name", "Name", 80, true),
		Line:    f.Text("line", "Line", 60, true),
		RouteID: f.ID("route_id", "Route", true),
		Stop:    f.Int("stop", "Stop on the route", 1, 999, true),
		Active:  f.Bool("active"),
	}
	if f.OK() {
		saved, err := s.svc.SavePoint(c.Actor(), id, in)
		if err == nil {
			return c.Redirect(path("/points/%d", saved), "ok", "Point of use saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := s.pointForm(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("point_form", d.Title, d)
}

// dayBox is one working day on the settings page.
type dayBox struct {
	Name  string
	Label string
}

var dayBoxes = func() []dayBox {
	var out []dayBox
	for _, d := range []time.Weekday{1, 2, 3, 4, 5, 6, 0} {
		out = append(out, dayBox{Name: fmt.Sprintf("day_%d", d), Label: d.String()})
	}
	return out
}()

type settingsPage struct {
	F    *web.Form
	Days []dayBox
}

func (s *server) settingsForm(c *web.Ctx) error {
	cal, err := s.svc.Calendar()
	if err != nil {
		return err
	}
	values := map[string]string{"start": cal.Start(), "hours": web.FormatFloat(cal.Hours)}
	for d, on := range cal.Days {
		values[fmt.Sprintf("day_%d", d)] = web.Checked(on)
	}
	return c.Render("settings", "Working time", settingsPage{F: web.NewForm(values), Days: dayBoxes})
}

func (s *server) settingsSave(c *web.Ctx) error {
	f := c.Form()
	in := domain.Calendar{Hours: f.Float("hours", "Working hours", 1, 24, true)}
	for d := range in.Days {
		in.Days[d] = f.Bool(fmt.Sprintf("day_%d", d))
	}
	if t, err := time.Parse("15:04", f.Text("start", "Start of the working day", 5, true)); err != nil {
		f.Fail("start", "Enter the start as HH:MM.")
	} else {
		in.StartMin = int64(t.Hour()*60 + t.Minute())
	}
	if f.OK() {
		err := s.svc.SaveCalendar(c.Actor(), in)
		if err == nil {
			return c.Redirect("/settings", "ok", "Working time saved. New signals use it.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Working time", settingsPage{F: f, Days: dayBoxes})
}
