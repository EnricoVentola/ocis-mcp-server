package oauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/owncloud/ocis-mcp-server/internal/client"
)

// fakeIssuer serves OIDC discovery and a userinfo endpoint that accepts only `valid` tokens.
type fakeIssuer struct {
	srv           *httptest.Server
	valid         map[string]bool
	userinfoCalls atomic.Int32
	discoverCalls atomic.Int32
	issuerClaim   string // issuer reported in discovery; defaults to the server URL
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	f := &fakeIssuer{valid: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/application/o/ocis/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		f.discoverCalls.Add(1)
		iss := f.issuerClaim
		if iss == "" {
			iss = f.issuer()
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":            iss,
			"userinfo_endpoint": f.srv.URL + "/application/o/userinfo/",
		})
	})
	mux.HandleFunc("/application/o/userinfo/", func(w http.ResponseWriter, r *http.Request) {
		f.userinfoCalls.Add(1)
		tok := r.Header.Get("Authorization")
		if len(tok) > 7 && f.valid[tok[7:]] {
			_, _ = w.Write([]byte(`{"sub":"u1"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) issuer() string { return f.srv.URL + "/application/o/ocis/" }

func makeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + enc.EncodeToString(b) + ".sig"
}

func goodClaims(f *fakeIssuer) map[string]any {
	return map[string]any{
		"iss":                f.issuer(),
		"sub":                "user-123",
		"aud":                "claude-client",
		"exp":                time.Now().Add(10 * time.Minute).Unix(),
		"scope":              "openid profile email",
		"preferred_username": "alice",
	}
}

func TestVerifyAcceptsValidToken(t *testing.T) {
	f := newFakeIssuer(t)
	tok := makeJWT(t, goodClaims(f))
	f.valid[tok] = true

	v := NewVerifier(f.issuer(), "claude-client", f.srv.Client())
	info, err := v.Verify(context.Background(), tok, nil)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if info.UserID != "user-123" {
		t.Errorf("UserID = %q, want user-123", info.UserID)
	}
	if got := info.Extra[tokenExtraKey]; got != tok {
		t.Errorf("Extra[access_token] not set to the raw token")
	}
	if len(info.Scopes) != 3 {
		t.Errorf("Scopes = %v, want 3 entries", info.Scopes)
	}
	if info.Expiration.IsZero() {
		t.Error("Expiration not set")
	}
}

func TestVerifyCachesAndDiscoversOnce(t *testing.T) {
	f := newFakeIssuer(t)
	tok := makeJWT(t, goodClaims(f))
	f.valid[tok] = true
	v := NewVerifier(f.issuer(), "claude-client", f.srv.Client())

	for range 3 {
		if _, err := v.Verify(context.Background(), tok, nil); err != nil {
			t.Fatalf("Verify: %v", err)
		}
	}
	if n := f.userinfoCalls.Load(); n != 1 {
		t.Errorf("userinfo calls = %d, want 1 (cached)", n)
	}

	// After the cache TTL the issuer is asked again (revocation takes effect).
	v.now = func() time.Time { return time.Now().Add(cacheTTL + time.Second) }
	if _, err := v.Verify(context.Background(), tok, nil); err != nil {
		t.Fatalf("Verify after TTL: %v", err)
	}
	if n := f.userinfoCalls.Load(); n != 2 {
		t.Errorf("userinfo calls after TTL = %d, want 2", n)
	}
	if n := f.discoverCalls.Load(); n != 1 {
		t.Errorf("discovery calls = %d, want 1", n)
	}
}

func TestVerifyRejects(t *testing.T) {
	f := newFakeIssuer(t)

	tests := []struct {
		name   string
		mutate func(map[string]any)
		token  string // overrides the generated token when set
		valid  bool   // whether the fake issuer's userinfo accepts it
	}{
		{name: "not a JWT", token: "opaque-token", valid: true},
		{name: "wrong issuer", mutate: func(c map[string]any) { c["iss"] = "https://evil.example.com/" }, valid: true},
		{name: "other client", mutate: func(c map[string]any) { c["aud"] = "some-other-app" }, valid: true},
		{name: "expired", mutate: func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }, valid: true},
		{name: "no expiry", mutate: func(c map[string]any) { delete(c, "exp") }, valid: true},
		{name: "forged or revoked (userinfo rejects)", valid: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tok := tt.token
			if tok == "" {
				c := goodClaims(f)
				if tt.mutate != nil {
					tt.mutate(c)
				}
				tok = makeJWT(t, c)
			}
			f.valid[tok] = tt.valid
			v := NewVerifier(f.issuer(), "claude-client", f.srv.Client())
			_, err := v.Verify(context.Background(), tok, nil)
			if !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("Verify error = %v, want ErrInvalidToken", err)
			}
		})
	}
}

func TestVerifyAcceptsAudienceArrayAndAzp(t *testing.T) {
	f := newFakeIssuer(t)
	v := NewVerifier(f.issuer(), "claude-client", f.srv.Client())

	c := goodClaims(f)
	c["aud"] = []string{"ocis", "claude-client"}
	tok := makeJWT(t, c)
	f.valid[tok] = true
	if _, err := v.Verify(context.Background(), tok, nil); err != nil {
		t.Errorf("aud array: %v", err)
	}

	c = goodClaims(f)
	c["aud"] = "ocis"
	c["azp"] = "claude-client"
	tok = makeJWT(t, c)
	f.valid[tok] = true
	if _, err := v.Verify(context.Background(), tok, nil); err != nil {
		t.Errorf("azp: %v", err)
	}
}

func TestVerifyDiscoveryIssuerMismatch(t *testing.T) {
	f := newFakeIssuer(t)
	f.issuerClaim = "https://other.example.com/"
	tok := makeJWT(t, goodClaims(f))
	f.valid[tok] = true

	v := NewVerifier(f.issuer(), "claude-client", f.srv.Client())
	_, err := v.Verify(context.Background(), tok, nil)
	if err == nil || errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("want a server error for issuer mismatch, got %v", err)
	}
}

func TestForwardTokenPutsTokenInContext(t *testing.T) {
	var got string
	next := func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
		got = client.BearerTokenFromContext(ctx)
		return nil, nil
	}
	h := ForwardToken()(next)

	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{
		TokenInfo: &auth.TokenInfo{Extra: map[string]any{tokenExtraKey: "tok-abc"}},
	}}
	if _, err := h(context.Background(), "tools/call", req); err != nil {
		t.Fatal(err)
	}
	if got != "tok-abc" {
		t.Errorf("token in context = %q, want tok-abc", got)
	}

	got = "unset"
	if _, err := h(context.Background(), "tools/call", &mcp.CallToolRequest{}); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("token without TokenInfo = %q, want empty", got)
	}
}
