package auditview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nais/fasit/internal/audit"
)

func TestActivityCardForCreatedAssignment(t *testing.T) {
	e := &audit.Entry{
		Action:      audit.ActionCreated,
		ObjectType:  audit.ObjectTypeFeatureAssignment,
		ObjectID:    "gargle",
		Actor:       "thokra-nav@nais/gargle/12345",
		Description: "version 2026-10-23-092122-383fe67 → kind=onprem",
		Metadata:    json.RawMessage(`{"assignmentId":"a1","target":{"kind":"onprem","tenant":"ci-nais"}}`),
	}

	rendered := renderToString(t, activityCard(e, ""))
	for _, want := range []string{
		`<a href="/features/gargle/assignments/a1"><code>2026-10-23-092122-383fe67</code></a>`,
		`<span class="label-filter-tag">kind: onprem</span>`,
		`<span class="label-filter-tag">tenant: ci-nais</span>`,
		`activity-action-created`,
		`href="https://github.com/nais/gargle/actions/runs/12345"`,
		`href="https://github.com/thokra-nav"`,
		`</svg>thokra-nav</a>`,
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("card missing %q\n%s", want, rendered)
		}
	}
	for _, unwanted := range []string{">assignment<", "via", "kind=onprem", "@thokra-nav"} {
		if strings.Contains(rendered, unwanted) {
			t.Errorf("card should not contain %q\n%s", unwanted, rendered)
		}
	}
}

func TestActivityTitle(t *testing.T) {
	tests := map[string]struct {
		entry *audit.Entry
		want  string
	}{
		"assignment without recorded version": {
			entry: &audit.Entry{Action: audit.ActionDeleted, ObjectType: audit.ObjectTypeFeatureAssignment, ObjectID: "gargle", Metadata: json.RawMessage(`{"assignmentId":"a1"}`)},
			want:  `<a href="/features/gargle/assignments/a1">Assignment</a>`,
		},
		"config key": {
			entry: &audit.Entry{Action: audit.ActionUpdated, ObjectType: audit.ObjectTypeConfiguration, ObjectID: "gargle/port"},
			want:  `<a href="/features/gargle/config#config-port"><code>port</code></a>`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := renderToString(t, activityTitle(tc.entry)); got != tc.want {
				t.Errorf("title = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestActivityActor(t *testing.T) {
	tests := map[string]struct {
		actor   string
		want    []string
		notWant []string
	}{
		"workflow actor links run and profile": {
			actor: "thokra-nav@nais/gargle/12345",
			want:  []string{`href="https://github.com/nais/gargle/actions/runs/12345"`, `href="https://github.com/thokra-nav"`, "</svg>thokra-nav</a>"},
		},
		"human actor is plain": {
			actor:   "vegar@nais.io",
			want:    []string{"vegar@nais.io"},
			notWant: []string{"href="},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rendered := renderToString(t, activityActor(tc.actor))
			for _, w := range tc.want {
				if !strings.Contains(rendered, w) {
					t.Errorf("actor missing %q: %s", w, rendered)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(rendered, w) {
					t.Errorf("actor should not contain %q: %s", w, rendered)
				}
			}
		})
	}
}
