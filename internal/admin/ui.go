package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/owncloud/ocis-mcp-server/internal/client"
	"github.com/owncloud/ocis-mcp-server/internal/oauth"
	"github.com/owncloud/ocis-mcp-server/internal/toolgate"
)

// AdminRoleID is the ID of oCIS's built-in Admin role (the same on every oCIS instance).
const AdminRoleID = "71881883-1768-46bd-a24d-a356a2afdf7f"

const (
	// sessionTTL is how long a dashboard sign-in lasts. The admin role is checked at sign-in.
	sessionTTL = time.Hour
	// loginTTL bounds the time between starting a sign-in and returning from the issuer.
	loginTTL = 10 * time.Minute
	// maxPending and maxUISessions cap the in-memory login and session stores.
	maxPending    = 1000
	maxUISessions = 200

	callbackPath = "/admin/callback"
)

// UI serves the admin dashboard. Sign-in uses the OAuth issuer (authorization code flow with
// PKCE, as a public client) and is granted only to users holding the oCIS Admin role, checked
// with the user's own token against oCIS. The dashboard is read-only.
type UI struct {
	verifier *oauth.Verifier
	ocis     *client.Client
	tracker  *Tracker
	gate     *toolgate.Gate
	http     *http.Client
	origin   string // public origin, e.g. https://mcp.example.com
	secure   bool   // set Secure cookies (public origin is https)
	now      func() time.Time

	mu       sync.Mutex
	pending  map[string]pendingLogin // state -> login in progress
	sessions map[string]uiSession    // session ID -> signed-in admin
}

type pendingLogin struct {
	verifier string
	expires  time.Time
}

type uiSession struct {
	user    string
	csrf    string // token required on every state-changing form submission
	expires time.Time
}

// NewUI returns the dashboard. origin is the server's public origin; the issuer must accept
// origin+"/admin/callback" as a redirect URI for the verifier's client ID.
func NewUI(verifier *oauth.Verifier, ocis *client.Client, tracker *Tracker, gate *toolgate.Gate, httpClient *http.Client, origin string) *UI {
	return &UI{
		verifier: verifier,
		ocis:     ocis,
		tracker:  tracker,
		gate:     gate,
		http:     httpClient,
		origin:   strings.TrimRight(origin, "/"),
		secure:   strings.HasPrefix(origin, "https://"),
		now:      time.Now,
		pending:  map[string]pendingLogin{},
		sessions: map[string]uiSession{},
	}
}

// RedirectURI is the OAuth redirect URI to register at the issuer.
func (u *UI) RedirectURI() string { return u.origin + callbackPath }

// Register mounts the dashboard routes on mux.
func (u *UI) Register(mux *http.ServeMux) {
	mux.Handle("GET /admin", u.headers(http.HandlerFunc(u.dashboard)))
	mux.Handle("GET /admin/login", u.headers(http.HandlerFunc(u.login)))
	mux.Handle("GET "+callbackPath, u.headers(http.HandlerFunc(u.callback)))
	mux.Handle("GET /admin/logout", u.headers(http.HandlerFunc(u.logout)))
	mux.Handle("GET /admin/tools", u.headers(http.HandlerFunc(u.toolsPage)))
	mux.Handle("POST /admin/tools", u.headers(http.HandlerFunc(u.toggleTool)))
}

// headers applies a strict policy to every dashboard response: no scripts or external
// resources, no framing, no caching, and no Referer to other sites (the callback URL carries
// the code). "same-origin" rather than "no-referrer", because under no-referrer browsers send
// "Origin: null" on form posts, which the Origin check on tool changes must refuse.
func (u *UI) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (u *UI) cookieName(base string) string {
	if u.secure {
		return "__Host-" + base // requires Secure, Path=/ and no Domain
	}
	return base
}

func (u *UI) setCookie(w http.ResponseWriter, base, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     u.cookieName(base),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   u.secure,
		SameSite: http.SameSiteLaxMode, // the issuer redirects back with a top-level GET
	})
}

// --- sign-in ---

func (u *UI) login(w http.ResponseWriter, r *http.Request) {
	ep, err := u.verifier.Discover(r.Context())
	if err != nil || ep.Authorization == "" || ep.Token == "" {
		slog.Error("admin UI: issuer discovery failed", "error", err)
		u.page(w, http.StatusBadGateway, "Sign-in unavailable", "The identity provider could not be reached. Try again shortly.", false)
		return
	}
	state, err1 := randomToken()
	pkce, err2 := randomToken()
	if err1 != nil || err2 != nil {
		u.page(w, http.StatusInternalServerError, "Sign-in failed", "Could not start the sign-in.", false)
		return
	}

	now := u.now()
	u.mu.Lock()
	for k, p := range u.pending {
		if now.After(p.expires) {
			delete(u.pending, k)
		}
	}
	full := len(u.pending) >= maxPending
	if !full {
		u.pending[state] = pendingLogin{verifier: pkce, expires: now.Add(loginTTL)}
	}
	u.mu.Unlock()
	if full {
		u.page(w, http.StatusServiceUnavailable, "Busy", "Too many sign-ins in progress. Try again in a few minutes.", false)
		return
	}

	// Bind the login to this browser so a sign-in started elsewhere cannot complete here.
	u.setCookie(w, "ocis-mcp-login", state, int(loginTTL.Seconds()))
	sum := sha256.Sum256([]byte(pkce))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {u.verifier.Audience()},
		"redirect_uri":          {u.RedirectURI()},
		"scope":                 {"openid profile email"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(ep.Authorization, "?") {
		sep = "&"
	}
	http.Redirect(w, r, ep.Authorization+sep+q.Encode(), http.StatusFound)
}

func (u *UI) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		slog.Warn("admin UI: sign-in refused by issuer", "error", e)
		u.page(w, http.StatusForbidden, "Sign-in cancelled", "The identity provider did not complete the sign-in.", true)
		return
	}
	state, code := q.Get("state"), q.Get("code")
	cookie, err := r.Cookie(u.cookieName("ocis-mcp-login"))
	u.setCookie(w, "ocis-mcp-login", "", -1)
	if state == "" || code == "" || err != nil || cookie.Value != state {
		u.page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in link is invalid or was started in another browser.", true)
		return
	}
	u.mu.Lock()
	p, ok := u.pending[state]
	delete(u.pending, state) // one-time use
	u.mu.Unlock()
	if !ok || u.now().After(p.expires) {
		u.page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in took too long or was already used.", true)
		return
	}

	token, err := u.exchange(r.Context(), code, p.verifier)
	if err != nil {
		slog.Warn("admin UI: code exchange failed", "error", err)
		u.page(w, http.StatusBadGateway, "Sign-in failed", "The identity provider did not issue a token.", true)
		return
	}
	info, err := u.verifier.Verify(r.Context(), token, r)
	if err != nil {
		slog.Warn("admin UI: token rejected", "reason", err.Error())
		u.page(w, http.StatusForbidden, "Sign-in failed", "The identity provider issued a token this server does not accept.", true)
		return
	}
	name, _ := info.Extra["username"].(string)
	if name == "" {
		name = info.UserID
	}

	admin, display, err := u.isOCISAdmin(r.Context(), token)
	if err != nil {
		slog.Warn("admin UI: role check failed", "user", name, "error", err)
		u.page(w, http.StatusBadGateway, "Sign-in failed", "Could not check your role in oCIS.", true)
		return
	}
	if !admin {
		slog.Warn("admin UI: access denied, not an oCIS admin", "user", name)
		u.page(w, http.StatusForbidden, "Access denied", "The dashboard is only available to oCIS administrators.", true)
		return
	}
	if display != "" {
		name = display
	}

	sid, err := randomToken()
	csrf, err2 := randomToken()
	if err == nil {
		err = err2
	}
	if err != nil {
		u.page(w, http.StatusInternalServerError, "Sign-in failed", "Could not create a session.", true)
		return
	}
	now := u.now()
	u.mu.Lock()
	for k, s := range u.sessions {
		if now.After(s.expires) {
			delete(u.sessions, k)
		}
	}
	if len(u.sessions) >= maxUISessions {
		for k := range u.sessions { // drop an arbitrary session rather than refuse an admin
			delete(u.sessions, k)
			break
		}
	}
	u.sessions[sid] = uiSession{user: name, csrf: csrf, expires: now.Add(sessionTTL)}
	u.mu.Unlock()

	slog.Info("admin UI: signed in", "user", name)
	u.setCookie(w, "ocis-mcp-admin", sid, int(sessionTTL.Seconds()))
	http.Redirect(w, r, "/admin", http.StatusFound)
}

// exchange trades an authorization code for an access token (public client with PKCE).
func (u *UI) exchange(ctx context.Context, code, verifier string) (string, error) {
	ep, err := u.verifier.Discover(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {u.RedirectURI()},
		"client_id":     {u.verifier.Audience()},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := u.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		return "", fmt.Errorf("token endpoint returned HTTP %d %s", resp.StatusCode, e.Error)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", errors.New("token response has no access_token")
	}
	return tok.AccessToken, nil
}

// isOCISAdmin asks oCIS, as the signed-in user, whether they hold the Admin role.
func (u *UI) isOCISAdmin(ctx context.Context, token string) (admin bool, displayName string, err error) {
	ctx = client.WithBearerToken(ctx, token)
	me, err := client.GetJSON[struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	}](ctx, u.ocis, "/graph/v1.0/me", nil)
	if err != nil {
		return false, "", err
	}
	if me.ID == "" {
		return false, "", errors.New("oCIS returned no user ID")
	}
	resp, err := client.PostJSON[struct {
		Assignments []struct {
			RoleID string `json:"roleId"`
		} `json:"assignments"`
	}](ctx, u.ocis, "/api/v0/settings/assignments-list", map[string]any{"account_uuid": me.ID})
	if err != nil {
		return false, "", err
	}
	for _, a := range resp.Assignments {
		if a.RoleID == AdminRoleID {
			return true, me.DisplayName, nil
		}
	}
	return false, me.DisplayName, nil
}

func (u *UI) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(u.cookieName("ocis-mcp-admin")); err == nil {
		u.mu.Lock()
		delete(u.sessions, c.Value)
		u.mu.Unlock()
	}
	u.setCookie(w, "ocis-mcp-admin", "", -1)
	u.page(w, http.StatusOK, "Signed out", "You have been signed out of the dashboard.", true)
}

// currentUser returns the signed-in admin for the request, if any.
func (u *UI) currentUser(r *http.Request) (string, bool) {
	s, ok := u.currentSession(r)
	return s.user, ok
}

func (u *UI) currentSession(r *http.Request) (uiSession, bool) {
	c, err := r.Cookie(u.cookieName("ocis-mcp-admin"))
	if err != nil {
		return uiSession{}, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	s, ok := u.sessions[c.Value]
	if !ok || u.now().After(s.expires) {
		delete(u.sessions, c.Value)
		return uiSession{}, false
	}
	return s, true
}

// --- tool switches ---

func (u *UI) toolsPage(w http.ResponseWriter, r *http.Request) {
	s, ok := u.currentSession(r)
	if !ok {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
		return
	}
	data := toolsData{Admin: s.user, Page: "tools", CSRF: s.csrf, Persistent: u.gate.Persistent(), Now: u.now()}
	data.UpdatedAt, data.UpdatedBy = u.gate.LastChange()
	for _, t := range u.gate.Catalog() {
		row := toolRow{ToolInfo: t, Disabled: u.gate.Disabled(t.Name)}
		data.Tools = append(data.Tools, row)
		if row.Disabled {
			data.DisabledCount++
		}
		if t.Name == r.URL.Query().Get("changed") {
			data.Changed = t.Name // only echo names of real tools
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := toolsTmpl.Execute(w, data); err != nil {
		slog.Error("admin UI: render failed", "error", err)
	}
}

// toggleTool switches one tool on or off. It requires a signed-in admin, the session's CSRF
// token and, when the browser sends one, an Origin header matching this server.
func (u *UI) toggleTool(w http.ResponseWriter, r *http.Request) {
	s, ok := u.currentSession(r)
	if !ok {
		u.page(w, http.StatusUnauthorized, "Signed out", "Your dashboard session has ended. Sign in again to change tools.", true)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != u.origin {
		u.page(w, http.StatusForbidden, "Request refused", "The request did not come from this dashboard.", false)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		u.page(w, http.StatusBadRequest, "Request refused", "The form could not be read.", false)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(s.csrf)) != 1 {
		u.page(w, http.StatusForbidden, "Request refused", "The form has expired. Reload the page and try again.", false)
		return
	}
	tool, action := r.PostForm.Get("tool"), r.PostForm.Get("action")
	if action != "enable" && action != "disable" {
		u.page(w, http.StatusBadRequest, "Request refused", "Unknown action.", false)
		return
	}
	if err := u.gate.Set(tool, action == "enable", s.user); err != nil {
		slog.Error("admin UI: changing tool failed", "tool", tool, "error", err)
		u.page(w, http.StatusInternalServerError, "Change not saved", "The tool setting could not be changed: "+err.Error(), false)
		return
	}
	http.Redirect(w, r, "/admin/tools?changed="+url.QueryEscape(tool), http.StatusSeeOther)
}

// --- pages ---

func (u *UI) dashboard(w http.ResponseWriter, r *http.Request) {
	user, ok := u.currentUser(r)
	if !ok {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
		return
	}
	now := u.now()
	data := dashboardData{Admin: user, Page: "connections", Now: now, Overview: u.tracker.Snapshot(), tracker: u.tracker}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := dashboardTmpl.Execute(w, data); err != nil {
		slog.Error("admin UI: render failed", "error", err)
	}
}

func (u *UI) page(w http.ResponseWriter, status int, title, message string, signIn bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = messageTmpl.Execute(w, struct {
		Title, Message string
		SignIn         bool
	}{title, message, signIn})
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
