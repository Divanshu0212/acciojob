package tms

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// KeyFingerprint is the first 8 hex chars of sha256(apiKey): the only form
// of a key that may be logged or stored in plain text.
func KeyFingerprint(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(sum[:])[:8]
}

// Registry hands out one *Client per API key, so each key has its own
// limiter, breaker, pincode cache and counters.
type Registry struct {
	baseURL string
	opts    []Option

	mu      sync.Mutex
	clients map[string]*Client
	closed  bool
}

// NewRegistry creates a registry; opts apply to every client it creates.
func NewRegistry(baseURL string, opts ...Option) *Registry {
	return &Registry{baseURL: baseURL, opts: opts, clients: map[string]*Client{}}
}

// Get returns the client for apiKey, creating it on first use. After Close
// it returns a closed client whose calls fail with ErrClosed.
func (r *Registry) Get(apiKey string) *Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[apiKey]; ok {
		return c
	}
	c := New(r.baseURL, apiKey, r.opts...)
	if r.closed {
		c.Close()
		return c
	}
	r.clients[apiKey] = c
	return c
}

// GetForTenant is Get plus Client.SetTenantID(tenantID) (when non-empty), so
// every CallRecord from that key carries the tenant for a single
// Registry-wide observer.
func (r *Registry) GetForTenant(apiKey, tenantID string) *Client {
	c := r.Get(apiKey)
	if tenantID != "" && c.TenantID() != tenantID {
		c.SetTenantID(tenantID)
	}
	return c
}

// Stats returns every client's stats keyed by key fingerprint.
func (r *Registry) Stats() map[string]ClientStats {
	r.mu.Lock()
	cs := make([]*Client, 0, len(r.clients))
	for _, c := range r.clients {
		cs = append(cs, c)
	}
	r.mu.Unlock()
	out := make(map[string]ClientStats, len(cs))
	for _, c := range cs {
		out[c.Fingerprint()] = c.Stats()
	}
	return out
}

// Close stops every client's dispatcher.
func (r *Registry) Close() {
	r.mu.Lock()
	cs := r.clients
	r.clients = map[string]*Client{}
	r.closed = true
	r.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
}
