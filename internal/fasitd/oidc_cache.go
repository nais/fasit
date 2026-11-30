package fasitd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/sync/singleflight"
)

// errAuthUnavailable marks failures to reach an environment's OIDC issuer, as
// opposed to a token being rejected.
var errAuthUnavailable = errors.New("oidc discovery unavailable")

const (
	oidcFetchTimeout    = 10 * time.Second
	discoveryRefresh    = time.Hour
	discoveryFailureTTL = 30 * time.Second
	maxDiscoveryDoc     = 1 << 20
)

// keySetCache holds each environment's signing keys, keyed by discovery URL.
// Entries are rediscovered after discoveryRefresh so changes to the discovery
// document (such as a new jwks_uri) are picked up; key rotation within a key
// set is handled by go-oidc refetching on an unknown key ID. When a refresh
// fails the previous keys stay in use, so a brief issuer outage does not lock
// fasitd out. Failed fetches are not retried for discoveryFailureTTL, and
// concurrent fetches for the same URL are collapsed into one.
type keySetCache struct {
	client *http.Client

	mu       sync.Mutex
	entries  map[string]keySetEntry
	failures map[string]discoveryFailure
	group    singleflight.Group
}

type keySetEntry struct {
	keySet  oidc.KeySet
	fetched time.Time
}

type discoveryFailure struct {
	err   error
	until time.Time
}

func newKeySetCache(client *http.Client) *keySetCache {
	return &keySetCache{
		client:   client,
		entries:  map[string]keySetEntry{},
		failures: map[string]discoveryFailure{},
	}
}

var defaultKeySets = newKeySetCache(&http.Client{Timeout: oidcFetchTimeout})

func getOIDCVerifier(issuer, discoveryURL, audience string, now time.Time) (*oidc.IDTokenVerifier, error) {
	keySet, err := defaultKeySets.get(issuer, discoveryURL, now)
	if err != nil {
		return nil, err
	}
	return oidc.NewVerifier(issuer, keySet, &oidc.Config{ClientID: audience}), nil
}

// get returns the key set for an issuer. Without an explicit discovery URL the
// issuer's /.well-known/openid-configuration is used and must name the same
// issuer; an explicit discovery URL (e.g. a proxy for an on-prem apiserver) is
// trusted as configured, and the token's iss is still checked against issuer.
func (c *keySetCache) get(issuer, discoveryURL string, now time.Time) (oidc.KeySet, error) {
	expectIssuer := ""
	if discoveryURL == "" {
		discoveryURL = strings.TrimSuffix(issuer, "/") + "/.well-known/openid-configuration"
		expectIssuer = issuer
	}

	c.mu.Lock()
	entry, cached := c.entries[discoveryURL]
	failure, failed := c.failures[discoveryURL]
	c.mu.Unlock()

	if cached && now.Sub(entry.fetched) < discoveryRefresh {
		return entry.keySet, nil
	}
	if failed && now.Before(failure.until) {
		if cached {
			return entry.keySet, nil
		}
		return nil, failure.err
	}

	// Detached from any single caller so a disconnecting client does not
	// cancel the fetch for the others.
	v, err, _ := c.group.Do(discoveryURL, func() (any, error) {
		return c.fetch(discoveryURL, expectIssuer)
	})

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		err = fmt.Errorf("%w: %w", errAuthUnavailable, err)
		c.failures[discoveryURL] = discoveryFailure{err: err, until: now.Add(discoveryFailureTTL)}
		if cached {
			return entry.keySet, nil
		}
		return nil, err
	}
	delete(c.failures, discoveryURL)
	keySet := v.(oidc.KeySet)
	c.entries[discoveryURL] = keySetEntry{keySet: keySet, fetched: now}
	return keySet, nil
}

func (c *keySetCache) fetch(discoveryURL, expectIssuer string) (oidc.KeySet, error) {
	ctx, cancel := context.WithTimeout(context.Background(), oidcFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build discovery request: %w", err)
	}
	resp, err := c.client.Do(req) // #nosec G704 -- discoveryURL comes from the environment's admin-configured OIDC settings, not the request
	if err != nil {
		return nil, fmt.Errorf("fetch discovery document: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("discovery document %s: status %d: %s", discoveryURL, resp.StatusCode, body)
	}

	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDiscoveryDoc)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode discovery document: %w", err)
	}
	if expectIssuer != "" && doc.Issuer != expectIssuer {
		return nil, fmt.Errorf("discovery document %s names issuer %q, want %q", discoveryURL, doc.Issuer, expectIssuer)
	}
	if doc.JWKSURI == "" {
		return nil, fmt.Errorf("discovery document %s has no jwks_uri", discoveryURL)
	}

	// The key set outlives this request; it only inherits the HTTP client.
	return oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), c.client), doc.JWKSURI), nil
}
