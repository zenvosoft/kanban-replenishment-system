package handlers

import (
	"fmt"
	"strconv"
	"strings"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
)

var scanSteps = []web.Option{
	{Value: domain.ScanEmpty, Label: "Bin is empty, send the card"},
	{Value: domain.ScanPick, Label: "Picked in the store"},
	{Value: domain.ScanDeliver, Label: "Delivered full to the line"},
}

type scanPage struct {
	F     *web.Form
	Steps []web.Option
}

func (s *server) scanForm(c *web.Ctx) error {
	step := c.Query("step")
	if step == "" {
		step = domain.ScanEmpty
	}
	return c.Render("scan", "Scan a card", scanPage{F: web.NewForm(map[string]string{"step": step}), Steps: scanSteps})
}

func (s *server) scan(c *web.Ctx) error {
	f := c.Form()
	step := f.Choice("step", "Step", scanSteps, true)
	card := f.Text("card", "Card", 30, true)
	if f.OK() {
		text, err := s.svc.Scan(c.Actor(), step, card)
		if err == nil {
			return c.Redirect("/scan?step="+step, "ok", text)
		}
		if !f.Absorb(err) {
			return err
		}
	}
	f.Values.Set("card", "") // the next scan must not be appended to the old one
	return c.RenderInvalid("scan", "Scan a card", scanPage{F: f, Steps: scanSteps})
}

func (s *server) cardSignal(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	at := f.DateTime("at", "Time", false)
	if err := formFault(f); err != nil {
		return err
	}
	x, err := s.svc.TriggerCard(c.Actor(), id, at)
	if err != nil {
		return err
	}
	return c.Redirect(path("/signals/%d", x.ID), "ok", "Signal sent. It is on the pull list now.")
}

func (s *server) cardLost(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	note := f.Text("reason", "Note", 300, false)
	if err := formFault(f); err != nil {
		return err
	}
	fresh, err := s.svc.ReplaceLostCard(c.Actor(), id, note)
	if err != nil {
		return err
	}
	return c.Redirect(path("/loops/%d", fresh.LoopID), "ok", "Print "+fresh.Code()+" now. It takes over from the lost card.")
}

func (s *server) cardWithdraw(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	loopID, err := s.svc.WithdrawCard(c.Actor(), id, reason)
	if err != nil {
		return err
	}
	return c.Redirect(path("/loops/%d", loopID), "ok", "Card withdrawn. Take its container out of the loop.")
}

type pullPage struct {
	F      *web.Form
	Rows   []domain.SignalRow
	Routes []web.Option
}

func (s *server) pullList(c *web.Ctx) error {
	rows, err := s.svc.PullList(queryID(c, "route"))
	if err != nil {
		return err
	}
	d := pullPage{F: web.NewForm(map[string]string{"route": c.Query("route")}), Rows: rows}
	if d.Routes, err = s.routeOptions(true); err != nil {
		return err
	}
	return c.Render("pull", "Pull list", d)
}

func (s *server) pick(c *web.Ctx) error {
	var ids []int64
	for _, v := range c.R.PostForm["signal"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return store.ErrNotFound
		}
		ids = append(ids, id)
	}
	t, err := s.svc.Pick(c.Actor(), ids)
	if err != nil {
		return err
	}
	return c.Redirect(path("/trips/%d", t.ID), "ok", fmt.Sprintf("%d container(s) on the cart.", len(ids)))
}

type tripListPage struct {
	F      *web.Form
	Rows   []domain.TripRow
	Pager  web.Pager
	Routes []web.Option
	States []web.Option
}

func (s *server) tripList(c *web.Ctx) error {
	rows, err := s.svc.Trips(c.Query("state") == "open", queryID(c, "route"))
	if err != nil {
		return err
	}
	d := tripListPage{States: []web.Option{{Value: "open", Label: "Under way"}}}
	d.F = web.NewForm(map[string]string{"route": c.Query("route"), "state": c.Query("state")})
	if d.Routes, err = s.routeOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("trips", "Trips", d)
}

func (s *server) tripView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	t, err := s.svc.TripByID(id)
	if err != nil {
		return err
	}
	return c.Render("trip", fmt.Sprintf("Trip %d", id), t)
}

func (s *server) tripDeliver(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	pieces := make(map[int64]int64)
	for key := range f.Values {
		raw, ok := strings.CutPrefix(key, "qty_")
		if !ok || f.Get(key) == "" {
			continue
		}
		signal, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return store.ErrNotFound
		}
		pieces[signal] = f.Int(key, "Pieces", 1, maxQty, true)
	}
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Deliver(c.Actor(), id, pieces); err != nil {
		return err
	}
	return c.Redirect(path("/trips/%d", id), "ok", fmt.Sprintf("%d container(s) delivered.", len(pieces)))
}

var signalStates = []web.Option{
	{Value: "late", Label: "Late"},
	{Value: domain.SignalOpen, Label: "To pick"},
	{Value: domain.SignalShort, Label: "Store is short"},
	{Value: domain.SignalPicked, Label: "On the way"},
	{Value: domain.SignalDelivered, Label: "Delivered"},
	{Value: domain.SignalCancelled, Label: "Cancelled"},
}

type signalListPage struct {
	F      *web.Form
	Rows   []domain.SignalRow
	Pager  web.Pager
	States []web.Option
	Export string
}

func (s *server) signals(c *web.Ctx) ([]domain.SignalRow, error) {
	return s.svc.Signals(c.Query("q"), c.Query("status"), queryDate(c, "from"), dayAfter(queryDate(c, "to")))
}

func (s *server) signalList(c *web.Ctx) error {
	rows, err := s.signals(c)
	if err != nil {
		return err
	}
	d := signalListPage{States: signalStates, Export: exportLink(c, "/signals/export.csv")}
	d.F = web.NewForm(map[string]string{"q": c.Query("q"), "status": c.Query("status"), "from": c.Query("from"), "to": c.Query("to")})
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("signals", "Signals", d)
}

func (s *server) signalExport(c *web.Ctx) error {
	rows, err := s.signals(c)
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, []string{
			whole(r.ID), r.Card.Code(), r.Part.Number, r.Point.Code, r.Route.Name, r.Loop.Source, r.StatusText(),
			stamp(r.At), stamp(r.Due), stamp(r.PickedAt), stamp(r.DeliveredAt), whole(r.Qty), whole(r.Delivered),
			decimals(r.Took.Hours(), 2), strconv.FormatBool(r.Late()), strconv.FormatBool(r.LastBin), r.ShortReason, r.By, r.PickedBy, r.DeliveredBy,
		})
	}
	return c.CSV("kanban-signals.csv", []string{
		"signal", "card", "part", "point", "route", "source", "status", "signalled_utc", "due_utc", "picked_utc", "delivered_utc",
		"qty", "delivered_qty", "working_hours", "late", "last_container", "short_reason", "signalled_by", "picked_by", "delivered_by",
	}, out)
}

func (s *server) signalView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.SignalByID(id)
	if err != nil {
		return err
	}
	return c.Render("signal", fmt.Sprintf("Signal %d", id), v)
}

// withReason runs an action on a signal that needs a reason.
func (s *server) withReason(c *web.Ctx, message string, act func(actor string, id int64, reason string) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	if err := formFault(f); err != nil {
		return err
	}
	if err := act(c.Actor(), id, reason); err != nil {
		return err
	}
	return c.Redirect(path("/signals/%d", id), "ok", message)
}

func (s *server) signalCancel(c *web.Ctx) error {
	return s.withReason(c, "Signal cancelled. Put the card back on the full container.", s.svc.CancelSignal)
}

func (s *server) signalPutBack(c *web.Ctx) error {
	return s.withReason(c, "Put back. The signal is on the pull list again.", s.svc.PutBack)
}

func (s *server) signalShort(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, true)
	until := f.Date("until", "Expected on", false)
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.SetShort(c.Actor(), id, reason, until); err != nil {
		return err
	}
	return c.Redirect(path("/signals/%d", id), "ok", "Marked as short. Tell the line.")
}

func (s *server) signalArrived(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := s.svc.ClearShort(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect(path("/signals/%d", id), "ok", "Back on the pull list.")
}
