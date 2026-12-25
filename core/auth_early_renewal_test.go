package core

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// makeJWT builds an unsigned JWT whose "exp" is the given time.
func makeJWT(id string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload := fmt.Sprintf(`{"jti":%q,"exp":%d}`, id, exp.Unix())
	return enc([]byte(`{"alg":"HS256"}`)) + "." + enc([]byte(payload)) + ".c2ln"
}

// expiringVMS issues real JWTs and records every request that arrives with a
// token other than the most recently issued one.
type expiringVMS struct {
	lifetime      time.Duration
	clockSkew     time.Duration // server clock minus local clock
	omitRefresh   bool          // refresh returns only "access"
	refreshStatus atomic.Int32  // non-zero: fail refreshes with this status
	refreshGate   *tokenGate    // optional: hold refreshes until released

	logins, refreshes, requests, rejected atomic.Int32

	mu      sync.Mutex
	current string
}

func (v *expiringVMS) issue(w http.ResponseWriter, id string, withRefresh bool) {
	now := time.Now().Add(v.clockSkew)
	token := makeJWT(id, now.Add(v.lifetime))
	v.mu.Lock()
	v.current = bearer(token)
	v.mu.Unlock()

	body := map[string]string{"access": token}
	if withRefresh {
		body["refresh"] = "refresh-" + id
	}
	w.Header().Set(HeaderDate, now.UTC().Format(http.TimeFormat))
	w.Header().Set(HeaderContentType, ContentTypeJSON)
	_ = json.NewEncoder(w).Encode(body)
}

func (v *expiringVMS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/token/":
		v.issue(w, fmt.Sprintf("login-%d", v.logins.Add(1)), true)
	case "/api/token/refresh/":
		n := v.refreshes.Add(1)
		if v.refreshGate != nil {
			v.refreshGate.enter()
		}
		if status := v.refreshStatus.Load(); status != 0 {
			http.Error(w, `{"detail":"refresh failed"}`, int(status))
			return
		}
		v.issue(w, fmt.Sprintf("refresh-%d", n), !v.omitRefresh)
	default:
		v.requests.Add(1)
		v.mu.Lock()
		ok := r.Header.Get(HeaderAuthorization) == v.current
		v.mu.Unlock()
		if !ok {
			v.rejected.Add(1)
			http.Error(w, `{"detail":"token expired"}`, http.StatusUnauthorized)
			return
		}
		writeOK(w)
	}
}

func startExpiringVMS(t *testing.T, vms *expiringVMS) *VMSSession {
	t.Helper()
	server := httptest.NewTLSServer(vms)
	t.Cleanup(server.Close)
	return newJWTTestSession(t, server)
}

// shiftExpiry moves the token's times as if d had passed since it was issued.
func shiftExpiry(session *VMSSession, d time.Duration) {
	j := jwtOf(session)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Token.renewAt = j.Token.renewAt.Add(-d)
	j.Token.expiresAt = j.Token.expiresAt.Add(-d)
}

func waitRenewed(t *testing.T, session *VMSSession) {
	t.Helper()
	j := jwtOf(session)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j.mu.RLock()
		busy := j.renewal != nil
		j.mu.RUnlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("background renewal did not finish")
}

func mustGet(t *testing.T, session *VMSSession) {
	t.Helper()
	if err := getViews(session); err != nil {
		t.Fatalf("request failed: %v", err)
	}
}

func requireCount(t *testing.T, name string, got *atomic.Int32, want int32) {
	t.Helper()
	if n := got.Load(); n != want {
		t.Errorf("%s = %d, want %d", name, n, want)
	}
}

// The reported problem: after an idle period longer than the token lifetime, the
// expired token must not be sent at all.
func TestEarlyRenewal_ExpiredTokenIsNeverSent(t *testing.T) {
	vms := &expiringVMS{lifetime: time.Hour}
	session := startExpiringVMS(t, vms)
	mustGet(t, session)

	shiftExpiry(session, 2*time.Hour)
	requireNoErrors(t, runConcurrently(20, func() error { return getViews(session) }))

	requireCount(t, "logins", &vms.logins, 1)
	requireCount(t, "refreshes", &vms.refreshes, 1)
	requireCount(t, "requests", &vms.requests, 21)
	requireCount(t, "rejected requests", &vms.rejected, 0)
}

// Close to expiration requests keep flowing with the old token while a single
// background refresh runs.
func TestEarlyRenewal_DoesNotBlockRequests(t *testing.T) {
	gate := newTokenGate()
	vms := &expiringVMS{lifetime: time.Hour, refreshGate: gate}
	session := startExpiringVMS(t, vms)
	mustGet(t, session)

	shiftExpiry(session, time.Hour-30*time.Second)
	// The refresh is held, so these finish only if they do not wait for it.
	requireNoErrors(t, runConcurrently(20, func() error { return getViews(session) }))
	gate.waitReached()
	gate.releaseAll()
	waitRenewed(t, session)
	mustGet(t, session)

	requireCount(t, "refreshes", &vms.refreshes, 1)
	requireCount(t, "logins", &vms.logins, 1)
	requireCount(t, "rejected requests", &vms.rejected, 0)
}

// A failed background refresh keeps the valid token and is not repeated on every
// request.
func TestEarlyRenewal_FailureKeepsTokenAndBacksOff(t *testing.T) {
	vms := &expiringVMS{lifetime: time.Hour}
	session := startExpiringVMS(t, vms)
	mustGet(t, session)

	vms.refreshStatus.Store(http.StatusServiceUnavailable)
	shiftExpiry(session, time.Hour-30*time.Second)
	for i := 0; i < 5; i++ {
		mustGet(t, session)
		waitRenewed(t, session)
	}
	requireCount(t, "refreshes", &vms.refreshes, 1)

	vms.refreshStatus.Store(0)
	shiftExpiry(session, jwtRenewRetryDelay)
	mustGet(t, session)
	waitRenewed(t, session)
	requireCount(t, "refreshes", &vms.refreshes, 2)
	requireCount(t, "rejected requests", &vms.rejected, 0)
}

// A refresh response without "refresh" keeps the previous refresh token.
func TestEarlyRenewal_RefreshTokenOmittedInResponse(t *testing.T) {
	vms := &expiringVMS{lifetime: time.Hour, omitRefresh: true}
	session := startExpiringVMS(t, vms)
	mustGet(t, session)

	for i := 0; i < 2; i++ {
		shiftExpiry(session, 2*time.Hour)
		mustGet(t, session)
	}
	requireCount(t, "logins", &vms.logins, 1)
	requireCount(t, "refreshes", &vms.refreshes, 2)
}

// The renewal schedule must not depend on the local and server clocks agreeing.
func TestEarlyRenewal_ClockSkew(t *testing.T) {
	for _, skew := range []time.Duration{-3 * time.Hour, 3 * time.Hour} {
		t.Run(skew.String(), func(t *testing.T) {
			vms := &expiringVMS{lifetime: time.Hour, clockSkew: skew}
			session := startExpiringVMS(t, vms)
			mustGet(t, session)

			j := jwtOf(session)
			j.mu.RLock()
			left := time.Until(j.Token.expiresAt)
			j.mu.RUnlock()
			if left < 59*time.Minute || left > time.Hour+time.Second {
				t.Errorf("token considered valid for %v, want about 1h", left)
			}
			mustGet(t, session)
			requireCount(t, "refreshes", &vms.refreshes, 0)
		})
	}
}

func TestJWTTokenSetExpiry(t *testing.T) {
	sentAt := time.Unix(1_800_000_000, 0)
	date := sentAt.UTC().Format(http.TimeFormat)
	cases := []struct {
		name               string
		access, date       string
		renewIn, expiresIn time.Duration // zero: unknown
	}{
		{"long lifetime", makeJWT("a", sentAt.Add(time.Hour)), date, time.Hour - jwtRenewBefore, time.Hour - jwtExpiryLeeway},
		{"short lifetime", makeJWT("a", sentAt.Add(20*time.Second)), date, 16 * time.Second, 19 * time.Second},
		{"no Date header", makeJWT("a", sentAt.Add(time.Hour)), "", time.Hour - jwtRenewBefore, time.Hour - jwtExpiryLeeway},
		{"already expired", makeJWT("a", sentAt.Add(-time.Second)), date, 0, 0},
		{"opaque token", "opaque", date, 0, 0},
		{"bad base64", "a.!!.c", date, 0, 0},
		{"no exp claim", "e30.e30.c", date, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			token := &jwtToken{Access: tc.access}
			token.setExpiry(sentAt, tc.date)
			if tc.expiresIn == 0 {
				if !token.renewAt.IsZero() || !token.expiresAt.IsZero() || token.expired(sentAt.Add(1000*time.Hour)) {
					t.Fatalf("expiration should be unknown, got %+v", token)
				}
				return
			}
			if got := token.renewAt.Sub(sentAt); got != tc.renewIn {
				t.Errorf("renew in %v, want %v", got, tc.renewIn)
			}
			if got := token.expiresAt.Sub(sentAt); got != tc.expiresIn {
				t.Errorf("expires in %v, want %v", got, tc.expiresIn)
			}
		})
	}
}
