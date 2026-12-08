package auditview

import (
	"strings"

	"github.com/nais/fasit/internal/audit"
	"github.com/nais/fasit/internal/ui/components"
	"github.com/nais/fasit/internal/ui/view"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// ActivityListParams configures the compact activity sidebar.
type ActivityListParams struct {
	Title   string
	AllHref string
	Entries []*audit.Entry
	// ScopeEnv is the "tenant/env" the list is already scoped to (e.g. an
	// instance page). Entries in that environment omit the location chip since
	// it would just repeat the context. Empty means show location for any entry
	// that has one.
	ScopeEnv string
}

// ActivityList renders the compact activity sidebar: one card per entry with
// the title and time on top, details in the middle, and the action/location
// and actor in the bottom corners.
func ActivityList(p ActivityListParams) g.Node {
	if len(p.Entries) == 0 {
		return nil
	}

	headerContent := []g.Node{h.H3(g.Text(p.Title))}
	if p.AllHref != "" {
		headerContent = append(headerContent, h.A(h.Href(p.AllHref), h.Class("link-muted"), g.Text("All →")))
	}

	return h.Section(
		h.Class("activity-section"),
		h.Div(h.Class("activity-header"), g.Group(headerContent)),
		h.Ul(h.Class("activity-list"), g.Map(p.Entries, func(e *audit.Entry) g.Node {
			return activityCard(e, p.ScopeEnv)
		})),
	)
}

func activityCard(e *audit.Entry, scopeEnv string) g.Node {
	return h.Li(
		h.Class("activity-card"),
		h.Div(
			h.Class("activity-card-top"),
			h.Div(h.Class("activity-title"), activityTitle(e)),
			h.Span(h.Class("activity-time"), h.Title(view.FormatTime(e.CreatedAt)), g.Text(view.RelativeTime(e.CreatedAt))),
		),
		activityBody(e, scopeEnv),
		h.Div(
			h.Class("activity-card-bottom"),
			activityAction(e),
			activityActor(e.Actor),
		),
	)
}

// activityTitle names what changed: the assignment version, the config key,
// or the resource itself, linked where there is a page for it.
func activityTitle(e *audit.Entry) g.Node {
	switch e.ObjectType {
	case audit.ObjectTypeFeatureAssignment:
		href := AssignmentHref(e)
		if version := assignmentVersion(e); version != "" {
			return linkOrText(href, h.Code(g.Text(version)))
		}
		if href != "" {
			return h.A(h.Href(href), g.Text("Assignment"))
		}
	case audit.ObjectTypeConfiguration:
		if i := strings.IndexByte(e.ObjectID, '/'); i > 0 {
			return linkOrText(ResourceHref(e), h.Code(g.Text(e.ObjectID[i+1:])))
		}
	}
	return ResourceLink(e)
}

// activityBody holds the details that do not fit in a corner: an assignment's
// target labels, a config value change, or a free-text description, followed
// by where the change applies.
func activityBody(e *audit.Entry, scopeEnv string) g.Node {
	var body g.Node
	switch {
	case e.ObjectType == audit.ObjectTypeConfiguration:
		body = ConfigChangeNode(e)
	case e.ObjectType == audit.ObjectTypeFeatureAssignment && e.Action == audit.ActionCreated:
		if target, ok := auditTarget(e); ok {
			body = h.Div(h.Class("activity-labels"), components.LabelPills(target))
		} else if t := auditTargetDescription(e); t != "" {
			body = g.Text(t)
		}
	default:
		if !IsDescriptionRedundant(e) {
			if desc := Description(e); desc != "" && assignmentVersion(e) == "" {
				body = g.Text(desc)
			}
		}
	}
	location := activityLocation(e, scopeEnv)
	if body == nil && location == nil {
		return nil
	}
	return h.Div(
		h.Class("activity-body"),
		g.If(body != nil, h.Div(body)),
		location,
	)
}

func activityAction(e *audit.Entry) g.Node {
	action := DisplayAction(e)
	return h.Span(
		h.Class("activity-action activity-action-"+action),
		actionIcon(action),
		g.Text(action),
	)
}

func activityLocation(e *audit.Entry, scopeEnv string) g.Node {
	if e.TenantName == "" || e.EnvironmentName == "" {
		if e.ObjectType == audit.ObjectTypeConfiguration {
			return h.Div(h.Class("activity-location"), EnvLink(e))
		}
		return nil
	}
	if e.TenantName+"/"+e.EnvironmentName == scopeEnv {
		return nil
	}
	return h.Div(h.Class("activity-location"), EnvLink(e))
}

// activityActor renders who made the change. A GitHub Actions actor gets a
// workflow icon linking the run and a GitHub icon with the username linking
// their profile; anyone else gets a person icon and their name.
func activityActor(actor string) g.Node {
	if actor == "" {
		return nil
	}
	if runURL := view.ActorWorkflowURL(actor); runURL != "" {
		user, _, _ := strings.Cut(actor, "@")
		return h.Span(
			h.Class("activity-actor"),
			h.A(h.Href(runURL), h.Class("activity-icon-link"), h.Title("Workflow run"), g.Attr("aria-label", "Workflow run"),
				g.Attr("target", "_blank"), g.Attr("rel", "noopener noreferrer"), workflowIcon()),
			h.A(h.Href("https://github.com/"+user), h.Class("activity-user"), h.Title("GitHub profile"),
				g.Attr("target", "_blank"), g.Attr("rel", "noopener noreferrer"), githubIcon(), g.Text(user)),
		)
	}
	return h.Span(h.Class("activity-actor"), h.Span(h.Class("activity-user"), personIcon(), g.Text(actor)))
}

// assignmentVersion returns the chart version recorded in an assignment
// entry's description ("version X" or "version X → target"), or "".
func assignmentVersion(e *audit.Entry) string {
	if e.ObjectType != audit.ObjectTypeFeatureAssignment {
		return ""
	}
	desc := strings.TrimSpace(e.Description)
	if !strings.HasPrefix(desc, "version ") {
		return ""
	}
	before, _, _ := strings.Cut(desc, "→")
	return strings.TrimSpace(strings.TrimPrefix(before, "version "))
}

func linkOrText(href string, content g.Node) g.Node {
	if href == "" {
		return content
	}
	return h.A(h.Href(href), content)
}
