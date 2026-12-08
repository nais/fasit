package auditview

import g "maragu.dev/gomponents"

func icon(body string) g.Node {
	return g.Raw(`<svg class="activity-icon" width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">` + body + `</svg>`)
}

func strokeIcon(paths string) g.Node {
	return icon(`<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` + paths + `</g>`)
}

func githubIcon() g.Node {
	return icon(`<path fill="currentColor" d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z"/>`)
}

func workflowIcon() g.Node {
	return strokeIcon(`<circle cx="8" cy="8" r="6.5"/><path d="M6.5 5.5v5l4-2.5z" fill="currentColor"/>`)
}

func personIcon() g.Node {
	return strokeIcon(`<circle cx="8" cy="5" r="2.75"/><path d="M2.5 14c.4-2.8 2.7-4.5 5.5-4.5s5.1 1.7 5.5 4.5"/>`)
}

func actionIcon(action string) g.Node {
	switch action {
	case "created":
		return strokeIcon(`<path d="M8 3v10M3 8h10"/>`)
	case "deleted", "uninstall", "uninstalled":
		return strokeIcon(`<path d="M3 4.5h10M6.5 4.5V3h3v1.5M4.5 4.5l.7 8.5h5.6l.7-8.5"/>`)
	case "updated":
		return strokeIcon(`<path d="M10.5 2.5l3 3L6 13H3v-3z"/>`)
	case "redeployed", "triggered":
		return strokeIcon(`<path d="M13 8a5 5 0 1 1-1.46-3.54"/><path d="M13 2.5v3h-3"/>`)
	default:
		return strokeIcon(`<circle cx="8" cy="8" r="2.5"/>`)
	}
}
