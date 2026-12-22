package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"golang.org/x/time/rate"

	"github.com/Divanshu0212/acciojob/internal/config"
)

// Console auth (docs/api-contract.md "Ops console"): users come from
// OPS_USERS; a session is a signed, HttpOnly, SameSite=Lax cookie
// (HMAC-SHA256 keyed from APP_SECRET) that expires after 12h. The role is
// re-read from OPS_USERS on every request, so removing a user or demoting
// a lead takes effect without waiting for the cookie to expire.

// Roles.
const (
	RoleOps  = "ops"
	RoleLead = "lead"
)

// SessionCookie is the console session cookie name.
const SessionCookie = "ndr_ops_session"

// DefaultSessionTTL is how long a login lasts.
const DefaultSessionTTL = 12 * time.Hour

// OpsIdentity is the logged-in console user.
type OpsIdentity struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

type identityKey struct{}

// IdentityFrom returns the console user a request was authenticated as.
func IdentityFrom(ctx context.Context) (OpsIdentity, bool) {
	id, ok := ctx.Value(identityKey{}).(OpsIdentity)
	return id, ok
}

// WithIdentity attaches an identity (tests, internal callers).
func WithIdentity(ctx context.Context, id OpsIdentity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// Auth verifies console credentials and sessions.
type Auth struct {
	users map[string]config.OpsUser
	key   []byte
	ttl   time.Duration
	now   func() time.Time

	limMu sync.Mutex
	lims  map[string]*rate.Limiter
}

// NewAuth builds an Auth. secret is APP_SECRET; ttl 0 = 12h; now nil = time.Now.
func NewAuth(users []config.OpsUser, secret string, ttl time.Duration, now func() time.Time) *Auth {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	if now == nil {
		now = time.Now
	}
	m := make(map[string]config.OpsUser, len(users))
	for _, u := range users {
		m[strings.ToLower(u.Username)] = u
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("ndr-ops-session-v1"))
	return &Auth{users: m, key: mac.Sum(nil), ttl: ttl, now: now, lims: map[string]*rate.Limiter{}}
}

// Check verifies a username/password in constant time (the comparison runs
// even for unknown users, against a dummy).
func (a *Auth) Check(username, password string) (OpsIdentity, bool) {
	u, ok := a.users[strings.ToLower(strings.TrimSpace(username))]
	want := "\x00no-such-user\x00"
	if ok {
		want = u.Password
	}
	hw, hg := sha256.Sum256([]byte(want)), sha256.Sum256([]byte(password))
	eq := subtle.ConstantTimeCompare(hw[:], hg[:]) == 1
	if !ok || !eq {
		return OpsIdentity{}, false
	}
	return OpsIdentity{Username: u.Username, Role: u.Role}, true
}

type sessionClaims struct {
	U   string `json:"u"`
	Exp int64  `json:"exp"`
}

func (a *Auth) sign(payload []byte) []byte {
	mac := hmac.New(sha256.New, a.key)
	mac.Write(payload)
	return mac.Sum(nil)
}

// Issue returns a cookie value for username.
func (a *Auth) Issue(username string) (string, time.Time) {
	exp := a.now().Add(a.ttl)
	b, _ := json.Marshal(sessionClaims{U: username, Exp: exp.Unix()})
	enc := base64.RawURLEncoding
	return enc.EncodeToString(b) + "." + enc.EncodeToString(a.sign(b)), exp
}

// Verify parses a cookie value and returns the current identity.
func (a *Auth) Verify(value string) (OpsIdentity, bool) {
	p, s, ok := strings.Cut(value, ".")
	if !ok {
		return OpsIdentity{}, false
	}
	enc := base64.RawURLEncoding
	payload, err1 := enc.DecodeString(p)
	sig, err2 := enc.DecodeString(s)
	if err1 != nil || err2 != nil || !hmac.Equal(sig, a.sign(payload)) {
		return OpsIdentity{}, false
	}
	var c sessionClaims
	if json.Unmarshal(payload, &c) != nil || a.now().Unix() >= c.Exp {
		return OpsIdentity{}, false
	}
	u, ok := a.users[strings.ToLower(c.U)]
	if !ok {
		return OpsIdentity{}, false
	}
	return OpsIdentity{Username: u.Username, Role: u.Role}, true
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (a *Auth) setCookie(w http.ResponseWriter, r *http.Request, value string, exp time.Time) {
	// Secure follows the request scheme so plain-http localhost demos can log in.
	c := &http.Cookie{Name: SessionCookie, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, //nolint:gosec // G124: Secure is set for every HTTPS request
		Secure: secureRequest(r), Expires: exp}
	if value == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(0, 0)
	} else {
		c.MaxAge = int(a.ttl / time.Second)
	}
	http.SetCookie(w, c)
}

// Identify returns the session identity of r, if any.
func (a *Auth) Identify(r *http.Request) (OpsIdentity, bool) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return OpsIdentity{}, false
	}
	return a.Verify(c.Value)
}

// RequireOps rejects requests without a valid session (401). Mutating
// requests must also be JSON (a cross-site HTML form cannot send that
// without a CORS preflight), on top of SameSite=Lax.
func (a *Auth) RequireOps(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := a.Identify(r)
		if !ok {
			WriteError(w, http.StatusUnauthorized, "unauthenticated", "login required")
			return
		}
		if !jsonOrBodyless(r) {
			WriteError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "send application/json")
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
	})
}

// RequireLead rejects non-lead users (403). Use after RequireOps.
func RequireLead(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFrom(r.Context())
		if !ok {
			WriteError(w, http.StatusUnauthorized, "unauthenticated", "login required")
			return
		}
		if id.Role != RoleLead {
			WriteError(w, http.StatusForbidden, "forbidden", "lead role required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func jsonOrBodyless(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if ct == "" {
		return r.ContentLength == 0
	}
	return strings.HasPrefix(ct, "application/json")
}

// loginAllowed rate-limits login attempts per client IP (10/min, burst 10).
func (a *Auth) loginAllowed(r *http.Request) bool {
	ip := middleware.GetClientIP(r.Context())
	if ip == "" {
		ip = r.RemoteAddr
		if i := strings.LastIndex(ip, ":"); i > 0 {
			ip = ip[:i]
		}
	}
	a.limMu.Lock()
	defer a.limMu.Unlock()
	if len(a.lims) > 10000 {
		a.lims = map[string]*rate.Limiter{}
	}
	l, ok := a.lims[ip]
	if !ok {
		l = rate.NewLimiter(rate.Every(6*time.Second), 10)
		a.lims[ip] = l
	}
	return l.Allow()
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (m *OpsModule) login(w http.ResponseWriter, r *http.Request) {
	if !m.Auth.loginAllowed(r) {
		WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts; wait a minute")
		return
	}
	var req loginReq
	if !decodeLenient(w, r, &req) {
		return
	}
	id, ok := m.Auth.Check(req.Username, req.Password)
	if !ok {
		WriteError(w, http.StatusUnauthorized, "bad_credentials", "wrong username or password")
		return
	}
	v, exp := m.Auth.Issue(id.Username)
	m.Auth.setCookie(w, r, v, exp)
	m.audit(r, id.Username, "login", "", nil)
	WriteJSON(w, http.StatusOK, id)
}

func (m *OpsModule) logout(w http.ResponseWriter, r *http.Request) {
	if id, ok := m.Auth.Identify(r); ok {
		m.audit(r, id.Username, "logout", "", nil)
	}
	m.Auth.setCookie(w, r, "", time.Time{})
	WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *OpsModule) me(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFrom(r.Context())
	WriteJSON(w, http.StatusOK, id)
}
