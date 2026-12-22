// Command robot-cell-performance-dashboard compares the cycle times and the
// faults of industrial robots.
package main

import (
	"context"
	"log"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/domain"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/handlers"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/auth"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/web"
	"zenvosoft.com/robot-cell-performance-dashboard/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Robot Cell Performance Dashboard",
		Tagline: "Compare cycle times and faults across robots",
		Accent:  "#b4400f",
		Port:    8032,
		RoleNames: map[string]string{
			auth.Viewer:     "Viewer",
			auth.Operator:   "Cell operator",
			auth.Supervisor: "Robot engineer",
		},
		Nav: []web.NavItem{
			{Label: "Live", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Compare robots", Path: "/compare", Role: auth.Viewer},
			{Label: "Fault analysis", Path: "/analysis", Role: auth.Viewer},
			{Label: "Fault log", Path: "/faults", Role: auth.Viewer},
			{Label: "Fixes", Path: "/fixes", Role: auth.Viewer},
			{Label: "Robots", Path: "/robots", Role: auth.Viewer},
			{Label: "Programs", Path: "/programs", Role: auth.Viewer},
			{Label: "Fault codes", Path: "/codes", Role: auth.Viewer},
			{Label: "Cells", Path: "/cells", Role: auth.Viewer},
			{Label: "Import", Path: "/import", Role: auth.Supervisor},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	app.OnStart(func(ctx context.Context) error {
		svc.Start(ctx, app.Log)
		return nil
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
