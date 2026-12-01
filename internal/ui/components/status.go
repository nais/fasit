package components

import (
	"strings"

	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

func Status(status string) g.Node {
	switch strings.ToUpper(status) {
	case "DEPLOYED":
		return g.Group([]g.Node{h.Span(h.Class("status-success"), g.Text("✓")), g.Text(" Deployed")})
	case "FAILED":
		return g.Group([]g.Node{h.Span(h.Class("status-error"), g.Text("✗")), g.Text(" Failed")})
	case "MISSING-DEPS":
		return g.Group([]g.Node{h.Span(h.Class("status-warning"), g.Text("⚠")), g.Text(" Missing deps")})
	case "MISSING-CONFIG":
		return g.Group([]g.Node{h.Span(h.Class("status-warning"), g.Text("⚠")), g.Text(" Missing config")})
	case "RENDER-ERROR":
		return g.Group([]g.Node{h.Span(h.Class("status-warning"), g.Text("⚠")), g.Text(" Render error")})
	case "SENT":
		return g.Group([]g.Node{h.Span(h.Class("status-pending"), g.Text("➤")), g.Text(" Sent")})
	case "INSTALLING":
		return g.Group([]g.Node{h.Span(h.Class("status-pending"), g.Text("⏳")), g.Text(" Installing")})
	case "PENDING", "PENDING-INSTALL", "PENDING-UPGRADE", "PENDING-ROLLBACK":
		return g.Group([]g.Node{h.Span(h.Class("status-pending"), g.Text("⏳")), g.Text(" Pending")})
	case "DISABLED":
		return g.Group([]g.Node{h.Span(h.Class("status-disabled"), g.Text("○")), g.Text(" Disabled")})
	case "ORPHANED":
		return g.Group([]g.Node{h.Span(h.Class("status-error"), g.Text("⚠")), g.Text(" Orphaned")})
	case "UNHEALTHY":
		return g.Group([]g.Node{h.Span(h.Class("status-warning"), g.Text("⚠")), g.Text(" Unhealthy")})
	case "UNKNOWN":
		return g.Group([]g.Node{h.Span(h.Class("status-pending"), g.Text("?")), g.Text(" Unknown")})
	case "ENABLED":
		return g.Group([]g.Node{h.Span(h.Class("status-success"), g.Text("✓")), g.Text(" Enabled")})
	case "OVERRIDDEN":
		return g.Group([]g.Node{h.Span(h.Class("status-disabled"), g.Text("⊘")), g.Text(" Overridden")})
	case "INACTIVE":
		return g.Group([]g.Node{h.Span(h.Class("status-disabled"), g.Text("◇")), g.Text(" Inactive")})
	default:
		return g.Text(status)
	}
}

func StatusClass(status string) string {
	switch strings.ToUpper(status) {
	case "DEPLOYED", "ENABLED":
		return "status-success"
	case "FAILED":
		return "status-error"
	case "MISSING-DEPS", "MISSING-CONFIG", "RENDER-ERROR", "UNHEALTHY":
		return "status-warning"
	case "SENT", "INSTALLING", "PENDING", "PENDING-INSTALL", "PENDING-UPGRADE", "PENDING-ROLLBACK":
		return "status-pending"
	case "DISABLED", "OVERRIDDEN", "INACTIVE":
		return "status-disabled"
	default:
		return "text-muted"
	}
}
