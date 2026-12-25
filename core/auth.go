package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	authenticators   []Authenticator
	authenticatorsMu sync.Mutex
)

type Authenticator interface {
	// authorize makes sure usable credentials are available.
	authorize(ctx context.Context) error
	// reject reports that a request sent with the given Authorization header failed
	// with err. If the VMS refused the credentials, they are not used again.
	reject(sentAuth string, err error)
	setAuthHeader(headers *http.Header)
	equal(other Authenticator) bool
}

// createAuthenticator creates a new Authenticator instance based on the provided VMSConfig.
// Each session gets its own authenticator instance to avoid global state issues.
//
// Priority: ApiToken > BasicAuth > JWT.
// JWT login defaults to POST /api/token/ with optional X-Tenant-Name when Tenant is set.
// When UseTenantTokenPath is true with Tenant, login uses POST /api/token/{tenant}/ instead.
func createAuthenticator(config *VMSConfig) (Authenticator, error) {
	var authenticator Authenticator

	if config.ApiToken != "" {
		authenticator = &ApiRTokenAuthenticator{
			Host:      config.Host,
			Port:      config.Port,
			SslVerify: config.SslVerifyEnabled(),
			Token:     config.ApiToken,
			Tenant:    config.Tenant,
		}
	} else if config.UseBasicAuth && config.Username != "" && config.Password != "" {
		authenticator = &BaseAuthAuthenticator{
			Host:      config.Host,
			Port:      config.Port,
			SslVerify: config.SslVerifyEnabled(),
			Username:  config.Username,
			Password:  config.Password,
			Tenant:    config.Tenant,
		}
	} else if config.Username != "" && config.Password != "" {
		jwtAuth := &JWTAuthenticator{
			Host:         config.Host,
			Port:         config.Port,
			SslVerify:    config.SslVerifyEnabled(),
			RespectProxy: config.RespectProxy,
			Username:     config.Username,
			Password:     config.Password,
			Tenant:       config.Tenant,
			Token:        &jwtToken{},
		}
		if config.UseTenantTokenPath && config.Tenant != "" {
			jwtAuth.useTenantTokenPath = true
		}
		tlsSettings, err := newVMSTLS(config)
		if err != nil {
			return nil, err
		}
		jwtAuth.tlsSettings = tlsSettings
		authenticator = jwtAuth
	}
	if authenticator != nil {
		authenticatorsMu.Lock()
		defer authenticatorsMu.Unlock()

		for _, existingAuthenticator := range authenticators {
			if existingAuthenticator.equal(authenticator) {
				return existingAuthenticator, nil
			}
		}
		authenticators = append(authenticators, authenticator)
		return authenticator, nil
	}

	panic("CreateAuthenticator: neither username/password nor apiToken are provided")
}

const (
	// jwtRenewBefore is how long before expiration an access token is renewed in the
	// background.
	jwtRenewBefore = 5 * time.Minute
	// jwtExpiryLeeway makes a token count as expired slightly early, so it does not
	// expire on its way to the VMS. Limited to 1/20 of the token lifetime.
	jwtExpiryLeeway = 5 * time.Second
	// jwtRenewRetryDelay is the pause after a failed background renewal.
	jwtRenewRetryDelay = 10 * time.Second
)

type jwtToken struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`

	// Local times derived from the access token's "exp" claim. Zero when the
	// expiration is unknown: the token is then renewed only after a 401/403.
	// A token refused by the VMS gets expiresAt set, so it is not sent again.
	renewAt   time.Time
	expiresAt time.Time
}

// setExpiry derives renewAt and expiresAt from the "exp" claim. The remaining
// lifetime is measured against the server's own clock (the Date response header)
// and counted from sentAt, so local clock skew does not matter.
func (t *jwtToken) setExpiry(sentAt time.Time, dateHeader string) {
	exp, ok := jwtExpiration(t.Access)
	if !ok {
		return
	}
	serverNow, err := http.ParseTime(dateHeader)
	if err != nil {
		serverNow = sentAt
	}
	lifetime := exp.Sub(serverNow)
	if lifetime <= 0 {
		// A token that was just issued cannot be expired; do not trust the clocks.
		return
	}
	t.renewAt = sentAt.Add(lifetime - min(jwtRenewBefore, lifetime/5))
	t.expiresAt = sentAt.Add(lifetime - min(jwtExpiryLeeway, lifetime/20))
}

func (t *jwtToken) expired(now time.Time) bool {
	return !t.expiresAt.IsZero() && !now.Before(t.expiresAt)
}

func (t *jwtToken) renewalDue(now time.Time) bool {
	return !t.renewAt.IsZero() && !now.Before(t.renewAt)
}

// jwtExpiration reads the "exp" claim. The signature is not verified: the value
// only schedules renewal, the VMS still decides whether the token is accepted.
func jwtExpiration(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(claims.Exp), 0), true
}

type JWTAuthenticator struct {
	Host         string
	Port         uint64
	SslVerify    bool
	RespectProxy bool
	Username     string
	Password     string
	Token        *jwtToken
	Tenant       string
	// useTenantTokenPath selects POST /api/token/{tenant}/ instead of X-Tenant-Name on /api/token/.
	useTenantTokenPath bool
	mu                 sync.RWMutex // Protects Token and renewal
	renewal            *jwtRenewal  // Renewal in progress, nil when there is none
	tlsSettings        *vmsTLS
}

// jwtRenewal is one renewal shared by all requests that need its result.
type jwtRenewal struct {
	done chan struct{} // closed when finished
	err  error         // read only after done is closed
}

func parseToken(rsp *http.Response) (*jwtToken, error) {
	var tokens jwtToken
	out, e := io.ReadAll(rsp.Body)
	if e != nil {
		return nil, e
	}
	e = json.Unmarshal(out, &tokens)
	if e != nil {
		return nil, e
	}
	return &tokens, nil
}

func (auth *JWTAuthenticator) refreshToken(client *http.Client) error {
	auth.mu.RLock()
	if auth.Token == nil || auth.Token.Refresh == "" {
		panic("refreshToken called without valid token - auth.initialized state is corrupted!")
	}
	refreshToken := auth.Token.Refresh
	auth.mu.RUnlock()

	server := auth.Host + ":" + strconv.FormatUint(auth.Port, 10)
	path := url.URL{
		Scheme: "https",
		Host:   server,
		Path:   "api/token/refresh/",
	}
	body, err := json.Marshal(map[string]string{"refresh": refreshToken})
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, path.String(), bytes.NewBuffer(body))
	if err != nil {
		return err
	}
	req.Header.Set(HeaderContentType, ContentTypeJSON)
	if auth.Tenant != "" {
		req.Header.Set(HeaderXTenantName, auth.Tenant)
	}

	sentAt := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Validate response first (reads body only on error)
	if err := validateResponse(resp, auth.Host, auth.Port); err != nil {
		return err
	}

	// Parse the token (reads body on success path)
	token, parseErr := parseToken(resp)
	if parseErr != nil {
		return parseErr
	}
	if token.Refresh == "" {
		// The VMS may return only a new access token; the refresh token stays valid.
		token.Refresh = refreshToken
	}
	token.setExpiry(sentAt, resp.Header.Get(HeaderDate))

	auth.mu.Lock()
	auth.Token = token
	auth.mu.Unlock()

	return nil
}

func (auth *JWTAuthenticator) acquireToken(client *http.Client) error {
	userPass := map[string]string{"username": auth.Username, "password": auth.Password}
	server := auth.Host + ":" + strconv.FormatUint(auth.Port, 10)
	body, err := json.Marshal(userPass)
	if err != nil {
		return err
	}
	// Default: POST /api/token/ (+ X-Tenant-Name when Tenant is set).
	// Opt-in (useTenantTokenPath): POST /api/token/{tenant}/ without the header.
	tokenPath := "api/token/"
	if auth.useTenantTokenPath && auth.Tenant != "" {
		tokenPath = "api/token/" + url.PathEscape(auth.Tenant) + "/"
	}
	path := url.URL{
		Scheme: "https",
		Host:   server,
		Path:   tokenPath,
	}

	req, err := http.NewRequest(http.MethodPost, path.String(), bytes.NewBuffer(body))
	if err != nil {
		return err
	}
	req.Header.Set(HeaderContentType, ContentTypeJSON)
	if !auth.useTenantTokenPath && auth.Tenant != "" {
		req.Header.Set(HeaderXTenantName, auth.Tenant)
	}

	sentAt := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Validate response first (reads body only on error)
	if err := validateResponse(resp, auth.Host, auth.Port); err != nil {
		return err
	}

	// Parse the token (reads body on success path)
	token, parseErr := parseToken(resp)
	if parseErr != nil {
		return parseErr
	}
	token.setExpiry(sentAt, resp.Header.Get(HeaderDate))

	auth.mu.Lock()
	auth.Token = token
	auth.mu.Unlock()

	return nil
}

// authorize makes sure there is an access token to send:
//   - missing, expired or rejected: renew it and wait for the result
//   - about to expire: renew it in the background and keep using the current one
//   - otherwise: nothing to do
//
// Only one renewal runs at a time. Everyone who needs it shares its result, success
// or error.
func (auth *JWTAuthenticator) authorize(ctx context.Context) error {
	auth.mu.Lock()
	now := time.Now()
	usable := auth.hasToken() && !auth.Token.expired(now)
	if usable && !auth.Token.renewalDue(now) {
		auth.mu.Unlock()
		return nil
	}
	renewal := auth.renewal
	if renewal == nil {
		renewal = &jwtRenewal{done: make(chan struct{})}
		auth.renewal = renewal
		go auth.renew(renewal)
	}
	auth.mu.Unlock()

	if usable {
		// A failed background renewal is retried after jwtRenewRetryDelay. Once the
		// token has expired, requests wait below and get the error.
		return nil
	}
	select {
	case <-renewal.done:
		return renewal.err
	case <-ctx.Done():
		return fmt.Errorf("waiting for VMS access token: %w", ctx.Err())
	}
}

// reject marks the current token as expired if it is the one the VMS refused. A
// late rejection of a token that was already replaced is ignored.
func (auth *JWTAuthenticator) reject(sentAuth string, err error) {
	apiErr, ok := asApiError(err)
	if !ok || (apiErr.StatusCode != http.StatusUnauthorized && apiErr.StatusCode != http.StatusForbidden) {
		return
	}
	if strings.Contains(apiErr.Body, "permission_denied") {
		// The token is fine, the user lacks permissions (see doRequestWithRetries).
		return
	}
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if auth.hasToken() && sentAuth == auth.authorization() {
		auth.Token.expiresAt = time.Now()
	}
}

// hasToken must be called with auth.mu held.
func (auth *JWTAuthenticator) hasToken() bool {
	return auth.Token != nil && auth.Token.Access != ""
}

// authorization returns the Authorization header value. Must be called with auth.mu held.
func (auth *JWTAuthenticator) authorization() string {
	return AuthTypeBearer + " " + auth.Token.Access
}

// renew requests a new token and publishes the result to everyone waiting for it.
func (auth *JWTAuthenticator) renew(renewal *jwtRenewal) {
	err := auth.requestToken()

	auth.mu.Lock()
	if err != nil && auth.Token != nil && !auth.Token.renewAt.IsZero() {
		auth.Token.renewAt = time.Now().Add(jwtRenewRetryDelay)
	}
	auth.renewal = nil
	auth.mu.Unlock()

	renewal.err = err
	close(renewal.done)
}

// requestToken refreshes the token, or logs in when there is nothing to refresh.
// It must be called without auth.mu held.
func (auth *JWTAuthenticator) requestToken() error {
	auth.mu.RLock()
	canRefresh := auth.Token != nil && auth.Token.Refresh != ""
	auth.mu.RUnlock()

	tr := &http.Transport{TLSClientConfig: auth.clientTLSConfig()}
	if auth.RespectProxy {
		tr.Proxy = http.ProxyFromEnvironment
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   20 * time.Second,
	}

	var err error
	if canRefresh {
		err = auth.refreshToken(client)
		// If there is an error while getting new token using refresh token and
		// that error is API error with status code 401, then refresh token is also
		// expired. Need to re-authenticate.
		if apiErr, ok := asApiError(err); ok {
			statusCode := apiErr.StatusCode
			if statusCode == http.StatusUnauthorized {
				err = auth.acquireToken(client)
			}
		}
	} else {
		err = auth.acquireToken(client)
	}

	return err
}

func (auth *JWTAuthenticator) clientTLSConfig() *tls.Config {
	if tlsConfig := auth.tlsSettings.clone(); tlsConfig != nil {
		return tlsConfig
	}
	// Only for authenticators built without createAuthenticator.
	return &tls.Config{
		InsecureSkipVerify: !auth.SslVerify, // #nosec G402 -- SslVerify holds the resolved VMSConfig.SslVerifyEnabled(). nosemgrep: go.lang.security.audit.crypto.insecure-skip-verify
		MinVersion:         tls.VersionTLS12,
	}
}

func (auth *JWTAuthenticator) setAuthHeader(headers *http.Header) {
	auth.mu.RLock()
	defer auth.mu.RUnlock()

	headers.Add(HeaderAuthorization, auth.authorization())
	if auth.Tenant != "" {
		headers.Add(HeaderXTenantName, auth.Tenant)
	}
}

func (auth *JWTAuthenticator) equal(other Authenticator) bool {
	otherAuth, ok := other.(*JWTAuthenticator)
	if !ok {
		return false
	}
	return auth.Username == otherAuth.Username &&
		auth.Password == otherAuth.Password &&
		auth.Host == otherAuth.Host &&
		auth.Port == otherAuth.Port &&
		auth.Tenant == otherAuth.Tenant &&
		auth.useTenantTokenPath == otherAuth.useTenantTokenPath &&
		auth.SslVerify == otherAuth.SslVerify &&
		auth.tlsSettings.equal(otherAuth.tlsSettings)
}

type ApiRTokenAuthenticator struct {
	Host      string
	Port      uint64
	SslVerify bool
	Token     string
	Tenant    string
}

func (auth *ApiRTokenAuthenticator) authorize(context.Context) error {
	// No-op for ApiRTokenAuthenticator
	return nil
}

func (auth *ApiRTokenAuthenticator) reject(string, error) {
	// No-op: there is nothing to renew
}

func (auth *ApiRTokenAuthenticator) setAuthHeader(headers *http.Header) {
	headers.Add("Authorization", "Api-Token "+auth.Token)
	if auth.Tenant != "" {
		headers.Add(HeaderXTenantName, auth.Tenant)
	}
}

func (auth *ApiRTokenAuthenticator) equal(other Authenticator) bool {
	otherAuth, ok := other.(*ApiRTokenAuthenticator)
	if !ok {
		return false
	}
	return auth.Token == otherAuth.Token &&
		auth.Host == otherAuth.Host &&
		auth.Port == otherAuth.Port &&
		auth.Tenant == otherAuth.Tenant &&
		auth.SslVerify == otherAuth.SslVerify
}

type BaseAuthAuthenticator struct {
	Host        string
	Port        uint64
	SslVerify   bool
	Username    string
	Password    string
	Tenant      string
	encodedAuth string // Cached Base64-encoded credentials
}

func (auth *BaseAuthAuthenticator) authorize(context.Context) error {
	if auth.encodedAuth != "" {
		return nil
	}
	// Pre-compute and cache the Base64-encoded Basic Auth credentials
	// This is called once during setup, avoiding repeated encoding on each request
	authStr := auth.Username + ":" + auth.Password
	auth.encodedAuth = base64.StdEncoding.EncodeToString([]byte(authStr))
	return nil
}

func (auth *BaseAuthAuthenticator) reject(string, error) {
	// No-op: there is nothing to renew
}

func (auth *BaseAuthAuthenticator) setAuthHeader(headers *http.Header) {
	// Use the pre-encoded credentials from authorize()
	headers.Add(HeaderAuthorization, AuthTypeBasic+" "+auth.encodedAuth)
	if auth.Tenant != "" {
		headers.Add(HeaderXTenantName, auth.Tenant)
	}
}

func (auth *BaseAuthAuthenticator) equal(other Authenticator) bool {
	otherAuth, ok := other.(*BaseAuthAuthenticator)
	if !ok {
		return false
	}
	return auth.Username == otherAuth.Username &&
		auth.Password == otherAuth.Password &&
		auth.Host == otherAuth.Host &&
		auth.Port == otherAuth.Port &&
		auth.Tenant == otherAuth.Tenant &&
		auth.SslVerify == otherAuth.SslVerify
}
