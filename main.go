// Command kanban-replenishment-system runs card loops between a store and the
// points of use on a line: empty bins become signals, signals become trips.
package main

import (
	"log"

	"zenvosoft.com/kanban-replenishment-system/internal/domain"
	"zenvosoft.com/kanban-replenishment-system/internal/handlers"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/auth"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/web"
	"zenvosoft.com/kanban-replenishment-system/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Kanban Replenishment",
		Tagline:   "An empty bin calls its own refill, and everybody sees which line runs out next.",
		Accent:    "#0b5394",
		Port:      8010,
		RoleNames: map[string]string{auth.Operator: "Team member", auth.Supervisor: "Material planner"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Scan a card", Path: "/scan", Role: auth.Operator},
			{Label: "Pull list", Path: "/pull", Role: auth.Viewer},
			{Label: "Trips", Path: "/trips", Role: auth.Viewer},
			{Label: "Points of use", Path: "/points", Role: auth.Viewer},
			{Label: "Kanban loops", Path: "/loops", Role: auth.Viewer},
			{Label: "Signals", Path: "/signals", Role: auth.Viewer},
			{Label: "Performance", Path: "/reports/performance", Role: auth.Viewer},
			{Label: "Card count review", Path: "/reports/sizing", Role: auth.Viewer},
			{Label: "Card check", Path: "/reports/cards", Role: auth.Viewer},
			{Label: "Parts", Path: "/parts", Role: auth.Viewer},
			{Label: "Routes", Path: "/routes", Role: auth.Viewer},
			{Label: "Working time", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	handlers.Register(app, domain.New(app.DB, app.Audit))
	return app.Run()
}
