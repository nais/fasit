package fasitd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type discoveryServer struct {
	*httptest.Server
	hits   atomic.Int32
	fail   atomic.Bool
	issuer atomic.Value
}

func newDiscoveryServer(t *testing.T) *discoveryServer {
	t.Helper()
	d := &discoveryServer{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		d.hits.Add(1)
		if d.fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		issuer, _ := d.issuer.Load().(string)
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":"%s/keys"}`, issuer, d.URL)
	}))
	t.Cleanup(d.Close)
	return d
}

func TestKeySetCacheRefreshesAndServesStaleOnFailure(t *testing.T) {
	d := newDiscoveryServer(t)
	c := newKeySetCache(d.Client())
	now := time.Unix(1_700_000_000, 0)

	first, err := c.get("https://issuer.example", d.URL, now)
	if err != nil {
		t.Fatalf("initial discovery: %v", err)
	}
	if _, err := c.get("https://issuer.example", d.URL, now.Add(discoveryRefresh-time.Second)); err != nil {
		t.Fatalf("cached lookup: %v", err)
	}
	if got := d.hits.Load(); got != 1 {
		t.Fatalf("fetches before refresh = %d, want 1", got)
	}

	refreshed, err := c.get("https://issuer.example", d.URL, now.Add(discoveryRefresh))
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if d.hits.Load() != 2 || refreshed == first {
		t.Errorf("expected a refetch producing a new key set after %v", discoveryRefresh)
	}

	d.fail.Store(true)
	stale, err := c.get("https://issuer.example", d.URL, now.Add(2*discoveryRefresh))
	if err != nil {
		t.Fatalf("failed refresh must keep serving the previous keys, got %v", err)
	}
	if stale != refreshed {
		t.Errorf("failed refresh replaced the cached key set")
	}
	if _, err := c.get("https://issuer.example", d.URL, now.Add(2*discoveryRefresh+time.Second)); err != nil {
		t.Fatalf("stale lookup within failure TTL: %v", err)
	}
	if got := d.hits.Load(); got != 3 {
		t.Errorf("fetches = %d, want 3 (failed refresh not retried within %v)", got, discoveryFailureTTL)
	}
}

func TestKeySetCacheRejectsIssuerMismatchOnDefaultDiscovery(t *testing.T) {
	d := newDiscoveryServer(t)
	d.issuer.Store("https://someone-else.example")
	c := newKeySetCache(d.Client())

	if _, err := c.get(d.URL, "", time.Now()); err == nil {
		t.Fatalf("expected issuer mismatch to be rejected")
	}

	d.issuer.Store(d.URL)
	if _, err := c.get(d.URL, "", time.Now().Add(discoveryFailureTTL+time.Second)); err != nil {
		t.Fatalf("matching issuer: %v", err)
	}
}

func TestSessionDeadline(t *testing.T) {
	exp := time.Unix(1_700_000_000, 0)
	tests := map[string]struct {
		identity *streamIdentity
		want     time.Time
		wantOK   bool
	}{
		"no identity":    {},
		"local dev":      {identity: &streamIdentity{unrestricted: true}},
		"without expiry": {identity: &streamIdentity{tenant: "nav", environment: "dev"}},
		"token with expiry": {
			identity: &streamIdentity{tenant: "nav", environment: "dev", expiresAt: exp},
			want:     exp.Add(sessionGrace), wantOK: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if tc.identity != nil {
				ctx = context.WithValue(ctx, identityKey{}, *tc.identity)
			}
			got, ok := sessionDeadline(ctx)
			if ok != tc.wantOK || !got.Equal(tc.want) {
				t.Errorf("sessionDeadline = %v, %v; want %v, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
