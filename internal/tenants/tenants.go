// Package tenants stores TMS API keys at rest, encrypted with AES-256-GCM
// under sha256(APP_SECRET), one tenants row per key fingerprint
// (docs/PLANNING.md §5.1, §9). Only the fingerprint (tms.KeyFingerprint)
// is ever logged.
package tenants

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/Divanshu0212/acciojob/internal/clock"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/tms"
)

// Errors.
var (
	ErrEmptyKey    = errors.New("tenants: empty api key")
	ErrDecrypt     = errors.New("tenants: cannot decrypt stored key (APP_SECRET changed?)")
	ErrKeyMismatch = errors.New("tenants: key fingerprint collision")
)

// Sealer encrypts and decrypts with AES-256-GCM. The ciphertext layout is
// nonce(12) || sealed.
type Sealer struct{ aead cipher.AEAD }

// NewSealer derives the AES key as sha256(secret).
func NewSealer(secret string) (*Sealer, error) {
	if secret == "" {
		return nil, errors.New("tenants: empty secret")
	}
	k := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts plaintext.
func (s *Sealer) Seal(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, plaintext, []byte("tms-api-key")), nil
}

// Open decrypts what Seal produced.
func (s *Sealer) Open(ct []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(ct) < n {
		return nil, ErrDecrypt
	}
	pt, err := s.aead.Open(nil, ct[:n], ct[n:], []byte("tms-api-key"))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// Tenant is a resolved tenant (APIKey is a secret: never log it).
type Tenant struct {
	ID     string
	KeyFP  string
	APIKey string
}

// Service upserts and resolves tenants. Decrypted keys are cached in memory.
type Service struct {
	st     *store.Store
	sealer *Sealer
	clock  clock.Clock

	mu    sync.RWMutex
	byID  map[string]string // tenant id -> api key
	byKey map[string]string // api key -> tenant id
}

// New builds a Service.
func New(st *store.Store, secret string, clk clock.Clock) (*Service, error) {
	s, err := NewSealer(secret)
	if err != nil {
		return nil, err
	}
	if clk == nil {
		clk = clock.Real{}
	}
	return &Service{st: st, sealer: s, clock: clk, byID: map[string]string{}, byKey: map[string]string{}}, nil
}

// Upsert returns the tenant for apiKey, creating it (encrypted) on first use.
func (s *Service) Upsert(ctx context.Context, apiKey string) (Tenant, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return Tenant{}, ErrEmptyKey
	}
	fp := tms.KeyFingerprint(apiKey)
	s.mu.RLock()
	id, ok := s.byKey[apiKey]
	s.mu.RUnlock()
	if ok {
		return Tenant{ID: id, KeyFP: fp, APIKey: apiKey}, nil
	}
	enc, err := s.sealer.Seal([]byte(apiKey))
	if err != nil {
		return Tenant{}, fmt.Errorf("tenants: seal: %w", err)
	}
	row, created, err := store.InsertTenantIfAbsent(ctx, s.st.Pool, fp, enc, "", s.clock.Now())
	if err != nil {
		return Tenant{}, err
	}
	if !created {
		pt, err := s.sealer.Open(row.KeyEnc)
		if err != nil {
			return Tenant{}, err
		}
		if subtle.ConstantTimeCompare(pt, []byte(apiKey)) != 1 {
			return Tenant{}, fmt.Errorf("%w (fp %s)", ErrKeyMismatch, fp)
		}
	}
	s.mu.Lock()
	s.byKey[apiKey] = row.ID
	s.byID[row.ID] = apiKey
	s.mu.Unlock()
	return Tenant{ID: row.ID, KeyFP: fp, APIKey: apiKey}, nil
}

// APIKey returns the plaintext key of a tenant (writeback.KeyResolver).
func (s *Service) APIKey(ctx context.Context, tenantID string) (string, error) {
	s.mu.RLock()
	k, ok := s.byID[tenantID]
	s.mu.RUnlock()
	if ok {
		return k, nil
	}
	row, err := store.GetTenant(ctx, s.st.Pool, tenantID)
	if err != nil {
		return "", fmt.Errorf("tenants: %w", err)
	}
	pt, err := s.sealer.Open(row.KeyEnc)
	if err != nil {
		return "", err
	}
	key := string(pt)
	s.mu.Lock()
	s.byID[tenantID] = key
	s.byKey[key] = tenantID
	s.mu.Unlock()
	return key, nil
}
