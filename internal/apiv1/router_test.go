package apiv1

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nais/fasit/internal/apiv1/sqlgen"
	"github.com/nais/fasit/internal/auth"
	"github.com/nais/fasit/internal/reconciler"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type staticVerifier struct {
	issuer    string
	principal auth.Principal
}

func (s staticVerifier) Issuer() string { return s.issuer }
func (s staticVerifier) Verify(context.Context, string) (auth.Principal, error) {
	return s.principal, nil
}

func newTestRouterWithPrincipal(t *testing.T, p auth.Principal) http.Handler {
	t.Helper()
	mw, err := auth.NewBearerMiddleware([]auth.BearerVerifier{
		staticVerifier{issuer: "https://issuer.test", principal: p},
	}, testLogger())
	if err != nil {
		t.Fatalf("NewBearerMiddleware: %v", err)
	}
	h := NewHandler(context.Background(), nil, testLogger())
	return newRouter(h, func(ctx context.Context) context.Context { return ctx }, mw, testLogger())
}

// bearerForTestIssuer is a syntactically valid JWT whose payload is {"iss":"https://issuer.test"}.
const bearerForTestIssuer = "Bearer eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiJodHRwczovL2lzc3Vlci50ZXN0In0.sig"

func TestRouteAuthorizationMatrix(t *testing.T) {
	zitadel := auth.Principal{Kind: auth.PrincipalZitadel, Actor: "op@nais.io"}
	github := auth.Principal{Kind: auth.PrincipalGitHub, Actor: "bot@nais/repo/42"}
	workload := auth.Principal{Kind: auth.PrincipalWorkload, Actor: "system:serviceaccount:nais-system:m8e"}

	tests := []struct {
		name       string
		principal  auth.Principal
		method     string
		path       string
		wantStatus int
	}{
		{"zitadel cannot POST assignment", zitadel, http.MethodPost, "/api/v1/assignments", http.StatusForbidden},
		{"github cannot list tenants", github, http.MethodGet, "/api/v1/tenants", http.StatusForbidden},
		{"github cannot list environments", github, http.MethodGet, "/api/v1/environments", http.StatusForbidden},
		{"github cannot list features", github, http.MethodGet, "/api/v1/features", http.StatusForbidden},
		{"github cannot list assignments", github, http.MethodGet, "/api/v1/assignments", http.StatusForbidden},
		{"workload cannot list environments", workload, http.MethodGet, "/api/v1/environments", http.StatusForbidden},
		{"workload cannot POST assignment", workload, http.MethodPost, "/api/v1/assignments", http.StatusForbidden},
		{"zitadel allowed on get assignment", zitadel, http.MethodGet, "/api/v1/assignments/not-a-uuid", http.StatusBadRequest},
		{"github allowed on get assignment", github, http.MethodGet, "/api/v1/assignments/not-a-uuid", http.StatusBadRequest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			router := newTestRouterWithPrincipal(t, tc.principal)
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", bearerForTestIssuer)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestCreateAssignmentRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	github := auth.Principal{Kind: auth.PrincipalGitHub, Actor: "bot@nais/repo/42"}
	router := newTestRouterWithPrincipal(t, github)

	bodies := []struct {
		name string
		body string
	}{
		{"unknown field targets typo", `{"chart":"oci://x","version":"1.0.0","targets":{"tenant":"dev"}}`},
		{"trailing json", `{"chart":"oci://x","version":"1.0.0"}{"extra":1}`},
		{"missing chart", `{"version":"1.0.0"}`},
		{"incomplete ref", `{"chart":"oci://x","version":"1.0.0","ref":{"owner":"nais"}}`},
	}

	for _, tc := range bodies {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assignments", bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", bearerForTestIssuer)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestLabelsContain(t *testing.T) {
	tests := []struct {
		name      string
		envLabels map[string]string
		target    map[string]string
		want      bool
	}{
		{"empty target matches", map[string]string{"tenant": "acme"}, map[string]string{}, true},
		{"exact match", map[string]string{"tenant": "acme", "env": "dev"}, map[string]string{"tenant": "acme"}, true},
		{"missing key does not match empty target value", map[string]string{"tenant": "acme"}, map[string]string{"team": ""}, false},
		{"present empty value matches empty target value", map[string]string{"team": ""}, map[string]string{"team": ""}, true},
		{"mismatched value", map[string]string{"tenant": "acme"}, map[string]string{"tenant": "globex"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := labelsContain(tc.envLabels, tc.target); got != tc.want {
				t.Errorf("labelsContain(%v, %v) = %v, want %v", tc.envLabels, tc.target, got, tc.want)
			}
		})
	}
}

func TestSanitizeDecisionMessage(t *testing.T) {
	got := sanitizeDecisionMessage(string(reconciler.ActionFailRender), "render error: secret-token-123")
	if got != "template render failed" {
		t.Errorf("got %q, want generic render error message", got)
	}

	msg := "missing dependencies: cert-manager"
	if got := sanitizeDecisionMessage(string(reconciler.ActionFailMissingDeps), msg); got != msg {
		t.Errorf("got %q, want %q", got, msg)
	}
}

func TestEnvironmentFromRowNullGCPProjectID(t *testing.T) {
	env, err := environmentFromRow(sqlgen.ListEnvironmentsRow{GcpProjectID: []byte("null")})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if env.GCPProjectID != nil {
		t.Errorf("GCPProjectID = %q, want nil", *env.GCPProjectID)
	}

	env, err = environmentFromRow(sqlgen.ListEnvironmentsRow{GcpProjectID: []byte(`"acme-dev"`)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if env.GCPProjectID == nil || *env.GCPProjectID != "acme-dev" {
		t.Errorf("GCPProjectID = %v, want acme-dev", env.GCPProjectID)
	}
}

func TestInvalidLabelQueryReturnsBadRequest(t *testing.T) {
	zitadel := auth.Principal{Kind: auth.PrincipalZitadel, Actor: "op@nais.io"}
	router := newTestRouterWithPrincipal(t, zitadel)

	for _, path := range []string{
		"/api/v1/environments?label=missing-equals",
		"/api/v1/environments?label==empty-key",
		"/api/v1/features/naiserator/environments?label=bad",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", bearerForTestIssuer)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (body: %s)", path, rec.Code, rec.Body.String())
		}
	}
}
