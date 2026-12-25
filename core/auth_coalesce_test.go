package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tokenGate holds token requests inside the test server handler until the test
// releases them. This makes the "leader is still authorizing" window explicit
// instead of relying on a sleep inside the handler.
type tokenGate struct {
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

func newTokenGate() *tokenGate {
	return &tokenGate{
		reached: make(chan struct{}),
		release: make(chan struct{}),
	}
}

// enter is called from the handler. It reports that a request arrived and then
// blocks until the test calls releaseAll.
func (g *tokenGate) enter() {
	g.once.Do(func() { close(g.reached) })
	<-g.release
}

// waitReached blocks until the first token request reaches the handler, which
// means the renewal is in progress.
func (g *tokenGate) waitReached() {
	<-g.reached
}

func (g *tokenGate) releaseAll() {
	close(g.release)
}

// followerParkTime gives freshly started follower goroutines time to block on
// the renewal. Followers perform no I/O before parking, so this is generous.
const followerParkTime = 200 * time.Millisecond

func newCoalesceTestAuth(host string, port uint64) *JWTAuthenticator {
	return &JWTAuthenticator{
		Host:      host,
		Port:      port,
		SslVerify: false,
		Username:  "testuser",
		Password:  "testpass",
		Token:     &jwtToken{},
	}
}

// rejectCurrent authorizes like a request whose token, the current one, was
// refused by the VMS.
func rejectCurrent(auth *JWTAuthenticator) error {
	auth.mu.RLock()
	rejected := auth.authorization()
	auth.mu.RUnlock()
	return authorizeRejected(auth, rejected)
}

// authorizeRejected authorizes like a request that was sent with the given
// Authorization header and got a 401.
func authorizeRejected(auth *JWTAuthenticator, sentAuth string) error {
	auth.reject(sentAuth, &ApiError{StatusCode: http.StatusUnauthorized})
	return auth.authorize(context.Background())
}

func assertToken(t *testing.T, auth *JWTAuthenticator, wantToken string) {
	t.Helper()

	auth.mu.RLock()
	defer auth.mu.RUnlock()

	if auth.Token.Access != wantToken {
		t.Errorf("access token = %q, want %q", auth.Token.Access, wantToken)
	}
}

func writeTokenResponse(w http.ResponseWriter, access, refresh string) {
	w.Header().Set(HeaderContentType, ContentTypeJSON)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"access":  access,
		"refresh": refresh,
	})
}

// TestNoRedundantAcquireWhileLeaderInFlight verifies that when many goroutines
// need a first token at once, only the leader performs the HTTP call and every
// follower reuses the token it obtained.
func TestNoRedundantAcquireWhileLeaderInFlight(t *testing.T) {
	var acquireCalls int32
	gate := newTokenGate()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/token/" {
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		n := atomic.AddInt32(&acquireCalls, 1)
		gate.enter()
		writeTokenResponse(w, "access-"+strconv.Itoa(int(n)), "refresh-"+strconv.Itoa(int(n)))
	}))
	defer server.Close()

	host, port := parseTestServerAddress(server.Listener.Addr().String())
	auth := newCoalesceTestAuth(host, port)

	const followers = 20
	results := make(chan error, followers+1)

	go func() { results <- auth.authorize(context.Background()) }()
	gate.waitReached() // Leader is inside its HTTP call

	for i := 0; i < followers; i++ {
		go func() { results <- auth.authorize(context.Background()) }()
	}
	time.Sleep(followerParkTime)
	gate.releaseAll()

	for i := 0; i < followers+1; i++ {
		if err := <-results; err != nil {
			t.Errorf("authorize failed: %v", err)
		}
	}

	if calls := atomic.LoadInt32(&acquireCalls); calls != 1 {
		t.Errorf("token acquisitions = %d, want 1 (redundant token requests!)", calls)
	}
	assertToken(t, auth, "access-1")
}

// TestNoRedundantRefreshWhileLeaderInFlight verifies the same coalescing for an
// already initialized authenticator, which is the case when a batch of requests
// fails with 401/403 and each handler asks for a refresh.
func TestNoRedundantRefreshWhileLeaderInFlight(t *testing.T) {
	var refreshCalls, acquireCalls int32
	gate := newTokenGate()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token/refresh/":
			n := atomic.AddInt32(&refreshCalls, 1)
			gate.enter()
			writeTokenResponse(w, "refreshed-"+strconv.Itoa(int(n)), "refresh-"+strconv.Itoa(int(n)))
		case "/api/token/":
			atomic.AddInt32(&acquireCalls, 1)
			writeTokenResponse(w, "acquired", "refresh-acquired")
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.Error(w, "unexpected path", http.StatusNotFound)
		}
	}))
	defer server.Close()

	host, port := parseTestServerAddress(server.Listener.Addr().String())
	auth := newCoalesceTestAuth(host, port)
	auth.Token = &jwtToken{Access: "stale-token", Refresh: "stale-refresh"}

	const followers = 20
	results := make(chan error, followers+1)

	go func() { results <- authorizeRejected(auth, bearer("stale-token")) }()
	gate.waitReached()

	for i := 0; i < followers; i++ {
		go func() { results <- authorizeRejected(auth, bearer("stale-token")) }()
	}
	time.Sleep(followerParkTime)
	gate.releaseAll()

	for i := 0; i < followers+1; i++ {
		if err := <-results; err != nil {
			t.Errorf("authorize failed: %v", err)
		}
	}

	if calls := atomic.LoadInt32(&refreshCalls); calls != 1 {
		t.Errorf("token refreshes = %d, want 1 (redundant token refreshes!)", calls)
	}
	if calls := atomic.LoadInt32(&acquireCalls); calls != 0 {
		t.Errorf("token acquisitions = %d, want 0 (refresh token was still valid)", calls)
	}
	assertToken(t, auth, "refreshed-1")
}

// TestWaitersShareFailedAuthorize verifies that callers waiting for a renewal that
// fails all get its error at once, instead of retrying one after another, and that
// the failure is not remembered: the next call tries again.
func TestWaitersShareFailedAuthorize(t *testing.T) {
	gate := newTokenGate()
	vms := &fakeVMS{t: t, acquireGate: gate, acquireFail: func(n int32) int {
		if n == 1 {
			return http.StatusInternalServerError
		}
		return 0
	}}
	server := httptest.NewTLSServer(vms)
	defer server.Close()

	host, port := parseTestServerAddress(server.Listener.Addr().String())
	auth := newCoalesceTestAuth(host, port)

	const callers = 5
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() { results <- auth.authorize(context.Background()) }()
	}
	gate.waitReached()
	time.Sleep(followerParkTime)
	gate.releaseAll()

	for i := 0; i < callers; i++ {
		if err := <-results; !ExpectStatusCodes(err, http.StatusInternalServerError) {
			t.Errorf("authorize error = %v, want the shared 500", err)
		}
	}
	requireCounts(t, vms, 1, 0)

	if err := auth.authorize(context.Background()); err != nil {
		t.Fatalf("authorize after failure: %v", err)
	}
	requireCounts(t, vms, 2, 0)
	assertToken(t, auth, "access-a2")
}

// TestWaitingHonorsContext verifies that a caller stops waiting when its context
// ends, without cancelling the renewal others wait for.
func TestWaitingHonorsContext(t *testing.T) {
	gate := newTokenGate()
	vms := &fakeVMS{t: t, acquireGate: gate}
	server := httptest.NewTLSServer(vms)
	defer server.Close()

	host, port := parseTestServerAddress(server.Listener.Addr().String())
	auth := newCoalesceTestAuth(host, port)

	// The impatient caller is the one that starts the renewal.
	ctx, cancel := context.WithCancel(context.Background())
	impatient := make(chan error, 1)
	go func() { impatient <- auth.authorize(ctx) }()
	gate.waitReached()
	patient := make(chan error, 1)
	go func() { patient <- auth.authorize(context.Background()) }()

	cancel() // the login is still held by the gate
	if err := <-impatient; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled caller got %v, want context.Canceled", err)
	}
	gate.releaseAll()
	if err := <-patient; err != nil {
		t.Errorf("patient caller failed: %v", err)
	}
	requireCounts(t, vms, 1, 0)
	assertToken(t, auth, "access-a1")
}

// TestSequentialAuthorizeIsNotCoalesced guards the other direction: coalescing
// must not swallow sequential rejections of different tokens, so each one still
// reaches the VMS, however recently the token was issued.
func TestSequentialAuthorizeIsNotCoalesced(t *testing.T) {
	var refreshCalls, acquireCalls int32

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token/":
			atomic.AddInt32(&acquireCalls, 1)
			writeTokenResponse(w, "acquired", "refresh-acquired")
		case "/api/token/refresh/":
			n := atomic.AddInt32(&refreshCalls, 1)
			writeTokenResponse(w, "refreshed-"+strconv.Itoa(int(n)), "refresh-"+strconv.Itoa(int(n)))
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.Error(w, "unexpected path", http.StatusNotFound)
		}
	}))
	defer server.Close()

	host, port := parseTestServerAddress(server.Listener.Addr().String())
	auth := newCoalesceTestAuth(host, port)

	for i := 0; i < 3; i++ {
		if err := rejectCurrent(auth); err != nil {
			t.Fatalf("sequential authorize %d failed: %v", i+1, err)
		}
	}

	if calls := atomic.LoadInt32(&acquireCalls); calls != 1 {
		t.Errorf("token acquisitions = %d, want 1", calls)
	}
	if calls := atomic.LoadInt32(&refreshCalls); calls != 2 {
		t.Errorf("token refreshes = %d, want 2", calls)
	}
	assertToken(t, auth, "refreshed-2")
}
