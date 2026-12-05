// Package oauth implements per-user OAuth for the HTTP transport: the MCP server acts as an
// OAuth protected resource (RFC 9728) whose authorization server is the OIDC provider oCIS
// already trusts (for example Authentik). Each caller's access token is verified here and then
// forwarded to oCIS, so every tool call runs as the signed-in user.
package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/owncloud/ocis-mcp-server/internal/client"
)

// tokenExtraKey is the TokenInfo.Extra key holding the raw access token.
const tokenExtraKey = "access_token"

// cacheTTL bounds how long a positive verification is reused before the issuer is asked
// again, so revoked tokens stop working within this window.
const cacheTTL = 60 * time.Second

// maxCacheEntries caps the verification cache; expired entries are pruned when it is full.
const maxCacheEntries = 10000

// Verifier checks bearer tokens against an OIDC issuer.
//
// A token is accepted only when all of the following hold:
//   - it is a JWT whose iss equals the configured issuer, whose aud (or azp) names the
//     configured client ID, and whose exp lies in the future;
//   - the issuer's userinfo endpoint accepts it, which proves the token is genuine and still
//     active (the claims above are trusted only after this check succeeds).
//
// Successful verifications are cached by token hash for at most cacheTTL.
type Verifier struct {
	issuer   string
	audience string
	http     *http.Client
	now      func() time.Time

	discoverMu sync.Mutex
	endpoints  Endpoints // set once discovery succeeds

	cacheMu sync.Mutex
	cache   map[[32]byte]cacheEntry
}

type cacheEntry struct {
	info  *auth.TokenInfo
	until time.Time
}

// NewVerifier returns a Verifier for tokens issued by issuer to the client audience.
func NewVerifier(issuer, audience string, httpClient *http.Client) *Verifier {
	return &Verifier{
		issuer:   issuer,
		audience: audience,
		http:     httpClient,
		now:      time.Now,
		cache:    make(map[[32]byte]cacheEntry),
	}
}

// claims are the JWT claims the verifier reads.
type claims struct {
	Issuer            string   `json:"iss"`
	Subject           string   `json:"sub"`
	Audience          audience `json:"aud"`
	AuthorizedParty   string   `json:"azp"`
	Expiry            int64    `json:"exp"`
	Scope             string   `json:"scope"`
	PreferredUsername string   `json:"preferred_username"`
}

// audience accepts the JWT aud claim as either a string or an array of strings.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// Verify implements auth.TokenVerifier.
func (v *Verifier) Verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	c, err := parseClaims(token)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", auth.ErrInvalidToken, err)
	}
	if !sameIssuer(c.Issuer, v.issuer) {
		return nil, fmt.Errorf("%w: unexpected issuer", auth.ErrInvalidToken)
	}
	if !slices.Contains(c.Audience, v.audience) && c.AuthorizedParty != v.audience {
		return nil, fmt.Errorf("%w: token was not issued to this client", auth.ErrInvalidToken)
	}
	if c.Expiry == 0 {
		return nil, fmt.Errorf("%w: token has no expiry", auth.ErrInvalidToken)
	}
	exp := time.Unix(c.Expiry, 0)
	now := v.now()
	if !exp.After(now) {
		return nil, fmt.Errorf("%w: token expired", auth.ErrInvalidToken)
	}

	key := sha256.Sum256([]byte(token))
	if info := v.cached(key, now); info != nil {
		slog.Debug("OAuth token accepted from cache", "user", c.PreferredUsername)
		return info, nil
	}

	if err := v.checkUserinfo(ctx, token); err != nil {
		return nil, err
	}
	slog.Debug("OAuth token verified with issuer", "user", c.PreferredUsername, "expires", exp.UTC().Format(time.RFC3339))

	info := &auth.TokenInfo{
		Scopes:     strings.Fields(c.Scope),
		Expiration: exp,
		UserID:     c.Subject,
		Extra: map[string]any{
			tokenExtraKey: token,
			"username":    c.PreferredUsername,
		},
	}
	until := now.Add(cacheTTL)
	if exp.Before(until) {
		until = exp
	}
	v.store(key, cacheEntry{info: info, until: until}, now)
	return info, nil
}

// parseClaims decodes (without verifying) the payload of a JWT.
func parseClaims(token string) (*claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("access token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("malformed JWT payload")
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, errors.New("malformed JWT claims")
	}
	return &c, nil
}

// sameIssuer compares issuer identifiers, ignoring a trailing slash.
func sameIssuer(a, b string) bool {
	return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

func (v *Verifier) cached(key [32]byte, now time.Time) *auth.TokenInfo {
	v.cacheMu.Lock()
	defer v.cacheMu.Unlock()
	e, ok := v.cache[key]
	if !ok {
		return nil
	}
	if !now.Before(e.until) {
		delete(v.cache, key)
		return nil
	}
	return e.info
}

func (v *Verifier) store(key [32]byte, e cacheEntry, now time.Time) {
	v.cacheMu.Lock()
	defer v.cacheMu.Unlock()
	if len(v.cache) >= maxCacheEntries {
		for k, old := range v.cache {
			if !now.Before(old.until) {
				delete(v.cache, k)
			}
		}
		if len(v.cache) >= maxCacheEntries {
			return // still full of live entries: skip caching rather than grow unbounded
		}
	}
	v.cache[key] = e
}

// checkUserinfo asks the issuer whether the token is genuine and active.
func (v *Verifier) checkUserinfo(ctx context.Context, token string) error {
	endpoint, err := v.userinfoEndpoint(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := v.http.Do(req)
	if err != nil {
		return fmt.Errorf("contacting OAuth issuer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))

	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: rejected by OAuth issuer", auth.ErrInvalidToken)
	default:
		return fmt.Errorf("OAuth issuer userinfo returned HTTP %d", resp.StatusCode)
	}
}

// Endpoints are the issuer endpoints found by OIDC discovery.
type Endpoints struct {
	Authorization string
	Token         string
	Userinfo      string
}

// userinfoEndpoint returns the issuer's userinfo endpoint, discovering it if needed.
func (v *Verifier) userinfoEndpoint(ctx context.Context) (string, error) {
	e, err := v.Discover(ctx)
	return e.Userinfo, err
}

// Discover returns the issuer's endpoints, running OIDC discovery once. A failed discovery
// is retried on the next call.
func (v *Verifier) Discover(ctx context.Context) (Endpoints, error) {
	v.discoverMu.Lock()
	defer v.discoverMu.Unlock()
	if v.endpoints.Userinfo != "" {
		return v.endpoints, nil
	}
	e, err := v.discover(ctx)
	if err != nil {
		return Endpoints{}, err
	}
	v.endpoints = e
	slog.Info("OAuth issuer discovered", "issuer", v.issuer, "userinfo_endpoint", e.Userinfo)
	return e, nil
}

func (v *Verifier) discover(ctx context.Context) (Endpoints, error) {
	fail := func(err error) (Endpoints, error) { return Endpoints{}, err }

	url := strings.TrimRight(v.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.http.Do(req)
	if err != nil {
		return fail(fmt.Errorf("OIDC discovery: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("OIDC discovery at %s returned HTTP %d", url, resp.StatusCode))
	}
	var doc struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		UserinfoEndpoint      string `json:"userinfo_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return fail(fmt.Errorf("OIDC discovery: %w", err))
	}
	if !sameIssuer(doc.Issuer, v.issuer) {
		return fail(fmt.Errorf("OIDC discovery: issuer %q does not match OCIS_MCP_OAUTH_ISSUER %q", doc.Issuer, v.issuer))
	}
	if doc.UserinfoEndpoint == "" {
		return fail(errors.New("OIDC discovery: issuer advertises no userinfo_endpoint"))
	}
	return Endpoints{
		Authorization: doc.AuthorizationEndpoint,
		Token:         doc.TokenEndpoint,
		Userinfo:      doc.UserinfoEndpoint,
	}, nil
}

// Issuer returns the configured issuer URL.
func (v *Verifier) Issuer() string { return v.issuer }

// Audience returns the OAuth client ID tokens must be issued to.
func (v *Verifier) Audience() string { return v.audience }

// ForwardToken is MCP server middleware that hands the caller's verified access token to the
// oCIS client for the duration of each request, so tools and resources run as that caller.
func ForwardToken() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
				if tok, ok := extra.TokenInfo.Extra[tokenExtraKey].(string); ok && tok != "" {
					ctx = client.WithBearerToken(ctx, tok)
				}
			}
			return next(ctx, method, req)
		}
	}
}
