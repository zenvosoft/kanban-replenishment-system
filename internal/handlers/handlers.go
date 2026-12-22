// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/auth"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
)

const maxQty = 1_000_000

type server struct {
	svc *domain.Service
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	s := &server{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)

	app.Page("GET /scan", auth.Operator, s.scanForm)
	app.Page("POST /scan", auth.Operator, s.scan)
	app.Page("POST /cards/{id}/signal", auth.Operator, s.cardSignal)
	app.Page("POST /cards/{id}/lost", auth.Operator, s.cardLost)
	app.Page("POST /cards/{id}/withdraw", auth.Supervisor, s.cardWithdraw)

	app.Page("GET /pull", auth.Viewer, s.pullList)
	app.Page("POST /pull", auth.Operator, s.pick)
	app.Page("GET /trips", auth.Viewer, s.tripList)
	app.Page("GET /trips/{id}", auth.Viewer, s.tripView)
	app.Page("POST /trips/{id}/deliver", auth.Operator, s.tripDeliver)

	app.Page("GET /signals", auth.Viewer, s.signalList)
	app.Page("GET /signals/export.csv", auth.Viewer, s.signalExport)
	app.Page("GET /signals/{id}", auth.Viewer, s.signalView)
	app.Page("POST /signals/{id}/cancel", auth.Operator, s.signalCancel)
	app.Page("POST /signals/{id}/putback", auth.Operator, s.signalPutBack)
	app.Page("POST /signals/{id}/short", auth.Operator, s.signalShort)
	app.Page("POST /signals/{id}/arrived", auth.Operator, s.signalArrived)

	app.Page("GET /loops", auth.Viewer, s.loopList)
	app.Page("GET /loops/export.csv", auth.Viewer, s.loopExport)
	app.Page("GET /loops/new", auth.Supervisor, s.loopNew)
	app.Page("POST /loops/new", auth.Supervisor, s.loopCreate)
	app.Page("GET /loops/import", auth.Supervisor, s.importForm)
	app.Page("POST /loops/import", auth.Supervisor, s.importLoops)
	app.Page("GET /loops/{id}", auth.Viewer, s.loopView)
	app.Page("GET /loops/{id}/edit", auth.Supervisor, s.loopEdit)
	app.Page("POST /loops/{id}/edit", auth.Supervisor, s.loopUpdate)
	app.Page("POST /loops/{id}/cards", auth.Supervisor, s.loopIssueCards)
	app.Page("GET /loops/{id}/print", auth.Viewer, s.loopPrint)
	app.Page("POST /loops/{id}/printed", auth.Supervisor, s.loopPrinted)

	app.Page("GET /points", auth.Viewer, s.pointList)
	app.Page("GET /points/new", auth.Supervisor, s.pointNew)
	app.Page("POST /points/new", auth.Supervisor, s.pointCreate)
	app.Page("GET /points/{id}", auth.Viewer, s.pointView)
	app.Page("GET /points/{id}/edit", auth.Supervisor, s.pointEdit)
	app.Page("POST /points/{id}/edit", auth.Supervisor, s.pointUpdate)

	app.Page("GET /parts", auth.Viewer, s.partList)
	app.Page("GET /parts/new", auth.Supervisor, s.partNew)
	app.Page("POST /parts/new", auth.Supervisor, s.partCreate)
	app.Page("GET /parts/{id}/edit", auth.Supervisor, s.partEdit)
	app.Page("POST /parts/{id}/edit", auth.Supervisor, s.partUpdate)

	app.Page("GET /routes", auth.Viewer, s.routeList)
	app.Page("GET /routes/new", auth.Supervisor, s.routeNew)
	app.Page("POST /routes/new", auth.Supervisor, s.routeCreate)
	app.Page("GET /routes/{id}/edit", auth.Supervisor, s.routeEdit)
	app.Page("POST /routes/{id}/edit", auth.Supervisor, s.routeUpdate)

	app.Page("GET /settings", auth.Supervisor, s.settingsForm)
	app.Page("POST /settings", auth.Supervisor, s.settingsSave)

	app.Page("GET /reports/performance", auth.Viewer, s.performance)
	app.Page("GET /reports/performance/export.csv", auth.Viewer, s.performanceExport)
	app.Page("GET /reports/sizing", auth.Viewer, s.sizing)
	app.Page("GET /reports/sizing/export.csv", auth.Viewer, s.sizingExport)
	app.Page("GET /reports/cards", auth.Viewer, s.cardCheck)

	app.API("GET /api/v1/loops", auth.Viewer, s.apiLoops)
	app.API("GET /api/v1/pull-list", auth.Viewer, s.apiPullList)
	app.API("POST /api/v1/signals", auth.Operator, s.apiSignal)
	app.API("GET /api/v1/signals/{id}", auth.Viewer, s.apiSignalView)
	app.API("POST /api/v1/scans", auth.Operator, s.apiScan)
}

func (s *server) dashboard(c *web.Ctx) error {
	d, err := s.svc.DashboardData()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", d)
}

// recordForm is the data of a simple add or edit page.
type recordForm struct {
	F      *web.Form
	New    bool
	Title  string
	Action string
	Back   string
}

// formFault turns the errors of a small form without its own page into one
// message, which is shown on the page the form came from.
func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	messages := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		messages = append(messages, m)
	}
	sort.Strings(messages)
	return fault.Invalid("", "%s", messages[0])
}

// saved finishes an add or edit form: it redirects after success, shows the
// form again for a broken rule, and passes on any other error.
func saved(c *web.Ctx, page string, d recordForm, target, message string, save func() error) error {
	if d.F.OK() {
		err := save()
		if err == nil {
			return c.Redirect(target, "ok", message)
		}
		if !d.F.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid(page, d.Title, d)
}

func queryID(c *web.Ctx, name string) int64 {
	id, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

// queryDate reads a local calendar date from the address, or the zero time.
func queryDate(c *web.Ctx, name string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", c.Query(name), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// dayAfter turns an inclusive end date into an exclusive limit.
func dayAfter(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.AddDate(0, 0, 1)
}

// period reads from and to, defaulting to the last 30 days. Both are dates.
func period(c *web.Ctx) (from, to time.Time) {
	if to = queryDate(c, "to"); to.IsZero() {
		to = domain.Today()
	}
	if from = queryDate(c, "from"); from.IsZero() {
		from = to.AddDate(0, 0, -29)
	}
	return from, to
}

func exportLink(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

// stamp formats a time for exports and the API; zero gives "".
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func whole(n int64) string { return strconv.FormatInt(n, 10) }

func decimals(v float64, n int) string { return strconv.FormatFloat(v, 'f', n, 64) }

func path(format string, id int64) string { return fmt.Sprintf(format, id) }

// options turns records into choices.
func options[T any](list []T, one func(T) (int64, string)) []web.Option {
	out := make([]web.Option, 0, len(list))
	for _, x := range list {
		id, label := one(x)
		out = append(out, web.Option{Value: web.IDString(id), Label: label})
	}
	return out
}

func (s *server) routeOptions(activeOnly bool) ([]web.Option, error) {
	list, err := s.svc.Routes(activeOnly)
	return options(list, func(r domain.RouteRow) (int64, string) { return r.ID, r.Name }), err
}
