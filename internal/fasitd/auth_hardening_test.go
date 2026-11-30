package fasitd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testAudience = "fasit-audience"

func unsignedToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + enc.EncodeToString(payload) + ".c2ln"
}

func TestPrecheckKSAToken(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	valid := map[string]any{"sub": fasitdServiceAccount, "aud": []string{testAudience}, "exp": now.Add(time.Hour).Unix()}
	with := func(key string, value any) map[string]any {
		c := map[string]any{}
		maps.Copy(c, valid)
		c[key] = value
		return c
	}

	tests := map[string]struct {
		token   string
		wantErr bool
	}{
		"valid":                 {token: unsignedToken(t, valid)},
		"audience as string":    {token: unsignedToken(t, with("aud", testAudience))},
		"other service account": {token: unsignedToken(t, with("sub", "system:serviceaccount:default:default")), wantErr: true},
		"wrong audience":        {token: unsignedToken(t, with("aud", []string{"https://kubernetes.default.svc"})), wantErr: true},
		"expired":               {token: unsignedToken(t, with("exp", now.Add(-time.Second).Unix())), wantErr: true},
		"missing expiry":        {token: unsignedToken(t, with("exp", 0)), wantErr: true},
		"not a jwt":             {token: "garbage", wantErr: true},
		"bad payload encoding":  {token: "a.!!!.c", wantErr: true},
		"oversized":             {token: string(make([]byte, maxTokenSize+1)), wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := precheckKSAToken(tc.token, testAudience, now)
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestCheckListenerSecurity(t *testing.T) {
	tests := map[string]struct {
		addr     string
		insecure bool
		wantErr  bool
	}{
		"secure on all interfaces":     {addr: ":4445"},
		"insecure on loopback v4":      {addr: "127.0.0.1:4445", insecure: true},
		"insecure on loopback v6":      {addr: "[::1]:4445", insecure: true},
		"insecure on localhost":        {addr: "localhost:4445", insecure: true},
		"insecure on all interfaces":   {addr: ":4445", insecure: true, wantErr: true},
		"insecure on public interface": {addr: "0.0.0.0:4445", insecure: true, wantErr: true},
		"insecure with bad address":    {addr: "nonsense", insecure: true, wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := CheckListenerSecurity(tc.addr, tc.insecure)
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestGetOIDCVerifierCachesDiscoveryFailures(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	now := time.Now()
	for range 3 {
		if _, err := getOIDCVerifier("https://issuer.example", srv.URL, testAudience, now); err == nil {
			t.Fatalf("expected discovery failure")
		}
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("discovery fetched %d times within the failure TTL, want 1", got)
	}

	if _, err := getOIDCVerifier("https://issuer.example", srv.URL, testAudience, now.Add(discoveryFailureTTL+time.Second)); err == nil {
		t.Fatalf("expected discovery failure after TTL")
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("discovery fetched %d times after the failure TTL, want 2", got)
	}
}

type fakeServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s fakeServerStream) Context() context.Context { return s.ctx }

func TestStreamInterceptorRejectsJunkTokenWithoutLookup(t *testing.T) {
	var loads atomic.Int32
	loadContext := func(ctx context.Context) context.Context {
		loads.Add(1)
		return ctx
	}
	interceptor := NewStreamInterceptor(loadContext, testAudience, false, slog.New(slog.DiscardHandler))

	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer "+unsignedToken(t, map[string]any{"sub": "system:serviceaccount:default:attacker", "aud": testAudience, "exp": time.Now().Add(time.Hour).Unix()}),
		"x-fasit-tenant", "nav",
		"x-fasit-environment", "prod",
	))
	called := false
	err := interceptor(nil, fakeServerStream{ctx: ctx}, &grpc.StreamServerInfo{}, func(any, grpc.ServerStream) error {
		called = true
		return nil
	})

	if status.Code(err) != codes.Unauthenticated {
		t.Errorf("code = %v, want Unauthenticated", status.Code(err))
	}
	if msg := status.Convert(err).Message(); msg != "unauthenticated" {
		t.Errorf("message = %q, want a generic message", msg)
	}
	if called {
		t.Errorf("handler must not run for a rejected token")
	}
	if loads.Load() != 0 {
		t.Errorf("rejected token triggered %d context loads (DB lookups), want 0", loads.Load())
	}
}
