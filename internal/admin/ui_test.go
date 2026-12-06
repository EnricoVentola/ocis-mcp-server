package admin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/owncloud/ocis-mcp-server/internal/client"
	"github.com/owncloud/ocis-mcp-server/internal/config"
	"github.com/owncloud/ocis-mcp-server/internal/oauth"
)

const testClientID = "ocis-web-client"

func jwtFor(t *testing.T, iss, sub, username string) string {
	t.Helper()
	claims, _ := json.Marshal(map[string]any{
		"iss": iss, "sub": sub, "aud": testClientID, "preferred_username": username,
		"exp": time.Now().Add(5 * time.Minute).Unix(),
	})
	e := base64.RawURLEncoding
	return e.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + e.EncodeToString(claims) + ".sig"
}

// testEnv runs a fake OIDC issuer and a fake oCIS. The code "admin-code" yields a token for
// an oCIS admin, "user-code" one for a normal user.
type testEnv struct {
	idp, ocis  *httptest.Server
	ui         *UI
	mux        *http.ServeMux
	tokens     map[string]string // code -> access token
	accounts   map[string]string // token -> account ID
	lastVerify string            // code_verifier sent to the token endpoint
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := &testEnv{tokens: map[string]string{}, accounts: map[string]string{}}

	idpMux := http.NewServeMux()
	env.idp = httptest.NewServer(idpMux)
	t.Cleanup(env.idp.Close)
	issuer := env.idp.URL + "/application/o/ocis/"
	idpMux.HandleFunc("/application/o/ocis/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 issuer,
			"authorization_endpoint": env.idp.URL + "/authorize",
			"token_endpoint":         env.idp.URL + "/token",
			"userinfo_endpoint":      env.idp.URL + "/userinfo",
		})
	})
	idpMux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		env.lastVerify = r.Form.Get("code_verifier")
		tok, ok := env.tokens[r.Form.Get("code")]
		if !ok || r.Form.Get("client_id") != testClientID || r.Form.Get("grant_type") != "authorization_code" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 300})
	})
	idpMux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := env.accounts[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]; !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})

	env.ocis = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acct, ok := env.accounts[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/graph/v1.0/me":
			name := map[string]string{"acct-admin": "Alice Admin", "acct-user": "Uma User"}[acct]
			_ = json.NewEncoder(w).Encode(map[string]string{"id": acct, "displayName": name})
		case "/api/v0/settings/assignments-list":
			var body struct {
				AccountUUID string `json:"account_uuid"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			role := "d7beeea8-8ff4-406b-8fb6-ab2dd81e6b11" // User
			if body.AccountUUID == "acct-admin" {
				role = AdminRoleID
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"assignments": []map[string]string{{"accountUuid": body.AccountUUID, "roleId": role}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(env.ocis.Close)

	adminTok := jwtFor(t, issuer, "sub-admin", "alice")
	userTok := jwtFor(t, issuer, "sub-user", "uma")
	env.tokens["admin-code"], env.tokens["user-code"] = adminTok, userTok
	env.accounts[adminTok], env.accounts[userTok] = "acct-admin", "acct-user"

	cfg := &config.Config{OcisURL: env.ocis.URL, AuthMode: "oauth", Insecure: true, HTTPTimeout: 10 * time.Second}
	verifier := oauth.NewVerifier(issuer, testClientID, env.idp.Client())
	tracker := NewTracker(time.Hour)
	env.ui = NewUI(verifier, client.New(cfg), tracker, env.idp.Client(), "http://mcp.test")
	env.mux = http.NewServeMux()
	env.ui.Register(env.mux)
	return env
}

func (env *testEnv) do(t *testing.T, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://mcp.test"+path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	return rec
}

func cookieFrom(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.MaxAge >= 0 && c.Value != "" {
			return c
		}
	}
	return nil
}

// startLogin runs /admin/login and returns the state and the login cookie.
func (env *testEnv) startLogin(t *testing.T) (string, *http.Cookie) {
	t.Helper()
	rec := env.do(t, "/admin/login")
	if rec.Code != http.StatusFound {
		t.Fatalf("login status = %d body=%s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	q := loc.Query()
	if loc.Path != "/authorize" || q.Get("client_id") != testClientID || q.Get("redirect_uri") != "http://mcp.test/admin/callback" ||
		q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || q.Get("code_challenge") == "" {
		t.Fatalf("bad authorize redirect: %s", loc)
	}
	c := cookieFrom(rec, "ocis-mcp-login")
	if c == nil || c.Value != q.Get("state") || !c.HttpOnly {
		t.Fatalf("login cookie missing or not bound to state: %+v", c)
	}
	return q.Get("state"), c
}

func TestAdminSignInFlow(t *testing.T) {
	env := newTestEnv(t)

	// Not signed in: redirected to sign-in.
	if rec := env.do(t, "/admin"); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("anonymous /admin = %d %s", rec.Code, rec.Header().Get("Location"))
	}

	state, login := env.startLogin(t)
	rec := env.do(t, "/admin/callback?code=admin-code&state="+state, login)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin" {
		t.Fatalf("callback = %d body=%s", rec.Code, rec.Body)
	}
	// PKCE: the verifier sent to the token endpoint matches the challenge sent to /authorize.
	if env.lastVerify == "" {
		t.Error("no code_verifier sent")
	}
	sess := cookieFrom(rec, "ocis-mcp-admin")
	if sess == nil || !sess.HttpOnly || sess.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie = %+v", sess)
	}

	// Signed in: dashboard renders with security headers.
	rec = env.do(t, "/admin", sess)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Signed in as Alice Admin") {
		t.Fatalf("dashboard = %d %s", rec.Code, rec.Body)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("CSP = %q", csp)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Error("missing no-store / no-referrer headers")
	}

	// The state is one-time: replaying the callback fails.
	if rec := env.do(t, "/admin/callback?code=admin-code&state="+state, login); rec.Code != http.StatusBadRequest {
		t.Errorf("replayed callback = %d, want 400", rec.Code)
	}

	// Sign out invalidates the session server-side.
	env.do(t, "/admin/logout", sess)
	if rec := env.do(t, "/admin", sess); rec.Code != http.StatusFound {
		t.Errorf("after logout /admin = %d, want redirect", rec.Code)
	}
}

func TestAdminSignInPKCEMatches(t *testing.T) {
	env := newTestEnv(t)
	rec := env.do(t, "/admin/login")
	loc, _ := url.Parse(rec.Header().Get("Location"))
	challenge := loc.Query().Get("code_challenge")
	c := cookieFrom(rec, "ocis-mcp-login")
	env.do(t, "/admin/callback?code=admin-code&state="+loc.Query().Get("state"), c)
	sum := sha256.Sum256([]byte(env.lastVerify))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		t.Error("code_verifier does not match code_challenge")
	}
}

func TestAdminSignInRejectsNonAdmin(t *testing.T) {
	env := newTestEnv(t)
	state, login := env.startLogin(t)
	rec := env.do(t, "/admin/callback?code=user-code&state="+state, login)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "only available to oCIS administrators") {
		t.Fatalf("non-admin callback = %d %s", rec.Code, rec.Body)
	}
	if cookieFrom(rec, "ocis-mcp-admin") != nil {
		t.Error("non-admin must not get a session cookie")
	}
}

func TestAdminSignInRejectsBadCallbacks(t *testing.T) {
	env := newTestEnv(t)
	state, login := env.startLogin(t)

	cases := map[string]*httptest.ResponseRecorder{
		"no login cookie (started in another browser)": env.do(t, "/admin/callback?code=admin-code&state="+state),
		"state mismatch": env.do(t, "/admin/callback?code=admin-code&state=forged", login),
		"unknown state":  env.do(t, "/admin/callback?code=admin-code&state=forged", &http.Cookie{Name: "ocis-mcp-login", Value: "forged"}),
		"issuer error":   env.do(t, "/admin/callback?error=access_denied&state="+state, login),
	}
	for name, rec := range cases {
		if rec.Code < 400 || cookieFrom(rec, "ocis-mcp-admin") != nil {
			t.Errorf("%s: status %d, want an error and no session", name, rec.Code)
		}
	}

	// A code the issuer refuses.
	state, login = env.startLogin(t)
	if rec := env.do(t, "/admin/callback?code=bad&state="+state, login); rec.Code != http.StatusBadGateway {
		t.Errorf("refused code = %d, want 502", rec.Code)
	}
}

func TestAdminSessionExpires(t *testing.T) {
	env := newTestEnv(t)
	state, login := env.startLogin(t)
	rec := env.do(t, "/admin/callback?code=admin-code&state="+state, login)
	sess := cookieFrom(rec, "ocis-mcp-admin")
	env.ui.now = func() time.Time { return time.Now().Add(sessionTTL + time.Minute) }
	if rec := env.do(t, "/admin", sess); rec.Code != http.StatusFound {
		t.Errorf("expired session /admin = %d, want redirect", rec.Code)
	}
}

func TestSecureCookies(t *testing.T) {
	ui := NewUI(oauth.NewVerifier("https://idp", testClientID, http.DefaultClient), nil, NewTracker(time.Hour), http.DefaultClient, "https://mcp.example.com")
	rec := httptest.NewRecorder()
	ui.setCookie(rec, "ocis-mcp-admin", "v", 60)
	c := rec.Result().Cookies()[0]
	if c.Name != "__Host-ocis-mcp-admin" || !c.Secure || c.Path != "/" || c.Domain != "" {
		t.Errorf("cookie = %+v", c)
	}
	if ui.RedirectURI() != "https://mcp.example.com/admin/callback" {
		t.Errorf("RedirectURI = %q", ui.RedirectURI())
	}
}

func TestDashboardShowsTrackedSessions(t *testing.T) {
	env := newTestEnv(t)
	h := env.ui.tracker.Middleware()(okHandler)
	_, _ = h(context.Background(), "tools/call", toolReq("carol", "ocis_list_my_spaces"))

	state, login := env.startLogin(t)
	sess := cookieFrom(env.do(t, "/admin/callback?code=admin-code&state="+state, login), "ocis-mcp-admin")
	body := env.do(t, "/admin", sess).Body.String()
	for _, want := range []string{"carol", "ocis_list_my_spaces", "Connected now", "Request types (24h)", "<code>tools/call</code> 1", "Claude used a tool"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	if strings.Contains(body, "/private") {
		t.Error("dashboard leaked tool arguments")
	}
}
