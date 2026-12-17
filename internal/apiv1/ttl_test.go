package apiv1

import (
	"testing"
	"time"
)

func TestParseTTL(t *testing.T) {
	t.Run("empty means no expiry", func(t *testing.T) {
		expiresAt, err := parseTTL("")
		if err != nil {
			t.Fatalf("parseTTL(\"\"): %v", err)
		}
		if expiresAt != nil {
			t.Errorf("expected nil, got %v", expiresAt)
		}
	})

	t.Run("valid duration becomes absolute expiry", func(t *testing.T) {
		before := time.Now()
		expiresAt, err := parseTTL("24h")
		if err != nil {
			t.Fatalf("parseTTL(\"24h\"): %v", err)
		}
		if expiresAt == nil {
			t.Fatal("expected expiry, got nil")
		}
		if expiresAt.Before(before.Add(24*time.Hour)) || expiresAt.After(time.Now().Add(24*time.Hour+time.Minute)) {
			t.Errorf("expiry %v not ~24h in the future", expiresAt)
		}
	})

	for _, ttl := range []string{"banana", "24", "0", "-1h", "7d"} {
		t.Run("rejects "+ttl, func(t *testing.T) {
			if _, err := parseTTL(ttl); err == nil {
				t.Errorf("expected error for %q", ttl)
			}
		})
	}
}
