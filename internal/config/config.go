package config

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all configuration for the MCP server, loaded from environment variables.
type Config struct {
	// oCIS connection
	OcisURL string // OCIS_MCP_OCIS_URL

	// Authentication mode: "app-token", "oidc" or "oauth" (default: auto-detect).
	// "oauth" is per-user: each HTTP caller signs in at the OAuth issuer (e.g. Authentik) and
	// its own access token is forwarded to oCIS, so no shared oCIS credential is configured.
	AuthMode string // OCIS_MCP_AUTH_MODE

	// App Token auth (preferred for MCP)
	AppTokenUser  string // OCIS_MCP_APP_TOKEN_USER
	AppTokenValue string // OCIS_MCP_APP_TOKEN_VALUE

	// OIDC auth (alternative)
	OidcIssuer       string // OCIS_MCP_OIDC_ISSUER
	OidcClientID     string // OCIS_MCP_OIDC_CLIENT_ID
	OidcClientSecret string // OCIS_MCP_OIDC_CLIENT_SECRET
	OidcAccessToken  string // OCIS_MCP_OIDC_ACCESS_TOKEN

	// Education API (optional)
	EducationAccessToken string // OCIS_MCP_EDUCATION_ACCESS_TOKEN

	// Transport
	Transport string // OCIS_MCP_TRANSPORT ("stdio" | "http", default: "stdio")
	HTTPAddr  string // OCIS_MCP_HTTP_ADDR (default: "127.0.0.1:8090")

	// HTTPSecret is the shared secret required as `Authorization: Bearer <secret>` on the
	// HTTP transport's /mcp endpoint. When empty, the endpoint is unauthenticated and may
	// only be bound to a loopback address (enforced in validate).
	HTTPSecret string // OCIS_MCP_HTTP_SECRET

	// Per-user OAuth (AuthMode "oauth", HTTP transport only).
	//
	// OAuthIssuer is the issuer URL of the OIDC provider that oCIS trusts (for Authentik, the
	// provider's "OpenID Configuration Issuer", e.g. https://auth.example.com/application/o/ocis/).
	OAuthIssuer string // OCIS_MCP_OAUTH_ISSUER
	// OAuthAudience is the OAuth client ID the MCP client (e.g. claude.ai) signs in with. Access
	// tokens whose aud/azp claim does not name this client are rejected.
	OAuthAudience string // OCIS_MCP_OAUTH_AUDIENCE
	// PublicURL is the externally reachable URL of the /mcp endpoint, e.g.
	// https://mcp.example.com/mcp. It is advertised in the OAuth protected resource metadata.
	PublicURL string // OCIS_MCP_PUBLIC_URL
	// OAuthScopes are the scopes advertised to clients (space-separated in the env var).
	OAuthScopes []string // OCIS_MCP_OAUTH_SCOPES (default: "openid profile email offline_access")

	// AdminUI enables the web dashboard at /admin that lists connected MCP sessions. Sign-in
	// uses the OAuth issuer and requires the oCIS Admin role. Requires AuthMode "oauth".
	AdminUI bool // OCIS_MCP_ADMIN_UI

	// StateDir is a writable directory (typically a volume) where settings changed in the admin
	// dashboard, such as disabled tools, are saved. Empty keeps such changes in memory only.
	StateDir string // OCIS_MCP_STATE_DIR

	// Logging
	LogLevel string // OCIS_MCP_LOG_LEVEL (default: "info")

	// Security
	Insecure      bool          // OCIS_MCP_INSECURE
	TLSSkipVerify bool          // OCIS_MCP_TLS_SKIP_VERIFY
	HTTPTimeout   time.Duration // OCIS_MCP_HTTP_TIMEOUT (default: 30s)
}

// Load reads configuration from environment variables and validates it.
func Load() (*Config, error) {
	cfg := &Config{
		OcisURL:              os.Getenv("OCIS_MCP_OCIS_URL"),
		AuthMode:             os.Getenv("OCIS_MCP_AUTH_MODE"),
		AppTokenUser:         os.Getenv("OCIS_MCP_APP_TOKEN_USER"),
		AppTokenValue:        os.Getenv("OCIS_MCP_APP_TOKEN_VALUE"),
		OidcIssuer:           os.Getenv("OCIS_MCP_OIDC_ISSUER"),
		OidcClientID:         os.Getenv("OCIS_MCP_OIDC_CLIENT_ID"),
		OidcClientSecret:     os.Getenv("OCIS_MCP_OIDC_CLIENT_SECRET"),
		OidcAccessToken:      os.Getenv("OCIS_MCP_OIDC_ACCESS_TOKEN"),
		EducationAccessToken: os.Getenv("OCIS_MCP_EDUCATION_ACCESS_TOKEN"),
		Transport:            os.Getenv("OCIS_MCP_TRANSPORT"),
		HTTPAddr:             os.Getenv("OCIS_MCP_HTTP_ADDR"),
		HTTPSecret:           os.Getenv("OCIS_MCP_HTTP_SECRET"),
		OAuthIssuer:          os.Getenv("OCIS_MCP_OAUTH_ISSUER"),
		OAuthAudience:        os.Getenv("OCIS_MCP_OAUTH_AUDIENCE"),
		PublicURL:            os.Getenv("OCIS_MCP_PUBLIC_URL"),
		OAuthScopes:          strings.Fields(os.Getenv("OCIS_MCP_OAUTH_SCOPES")),
		AdminUI:              envBool("OCIS_MCP_ADMIN_UI"),
		StateDir:             os.Getenv("OCIS_MCP_STATE_DIR"),
		LogLevel:             os.Getenv("OCIS_MCP_LOG_LEVEL"),
		Insecure:             envBool("OCIS_MCP_INSECURE"),
		TLSSkipVerify:        envBool("OCIS_MCP_TLS_SKIP_VERIFY"),
	}

	// Defaults
	if cfg.Transport == "" {
		cfg.Transport = "stdio"
	}
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = "127.0.0.1:8090"
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}
	if len(cfg.OAuthScopes) == 0 {
		cfg.OAuthScopes = []string{"openid", "profile", "email", "offline_access"}
	}

	timeout := os.Getenv("OCIS_MCP_HTTP_TIMEOUT")
	if timeout == "" {
		cfg.HTTPTimeout = 30 * time.Second
	} else {
		d, err := time.ParseDuration(timeout)
		if err != nil {
			return nil, fmt.Errorf("invalid OCIS_MCP_HTTP_TIMEOUT %q: %w", timeout, err)
		}
		cfg.HTTPTimeout = d
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	cfg.AuthMode = selectAuthMode(cfg)
	return cfg, nil
}

func (c *Config) validate() error {
	if c.OcisURL == "" {
		return fmt.Errorf("OCIS_MCP_OCIS_URL is required")
	}

	u, err := url.Parse(c.OcisURL)
	if err != nil {
		return fmt.Errorf("invalid OCIS_MCP_OCIS_URL %q: %w", c.OcisURL, err)
	}

	if u.Scheme == "http" && !c.Insecure {
		return fmt.Errorf("OCIS_MCP_OCIS_URL uses plaintext HTTP. Set OCIS_MCP_INSECURE=true to allow this (dev only)")
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("OCIS_MCP_OCIS_URL must use http or https scheme, got %q", u.Scheme)
	}

	if c.Transport != "stdio" && c.Transport != "http" {
		return fmt.Errorf("OCIS_MCP_TRANSPORT must be 'stdio' or 'http', got %q", c.Transport)
	}

	if c.AdminUI && c.AuthMode != "oauth" {
		return fmt.Errorf("OCIS_MCP_ADMIN_UI requires OCIS_MCP_AUTH_MODE=oauth: admins sign in to the dashboard through the OAuth issuer")
	}

	switch c.AuthMode {
	case "", "app-token", "oidc":
	case "oauth":
		if err := c.validateOAuth(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("OCIS_MCP_AUTH_MODE must be 'app-token', 'oidc' or 'oauth', got %q", c.AuthMode)
	}

	// The HTTP transport invokes oCIS tools with the server's configured (often admin)
	// credential. Without an authentication secret, anyone who can reach the listener can
	// drive every tool. Refuse to start on a non-loopback bind unless a secret is set.
	// In oauth mode every request must carry a user's access token instead.
	if c.Transport == "http" && c.HTTPSecret == "" && c.AuthMode != "oauth" && !isLoopbackHost(c.HTTPAddr) {
		return fmt.Errorf(
			"OCIS_MCP_TRANSPORT=http is bound to non-loopback address %q with no authentication: "+
				"set OCIS_MCP_HTTP_SECRET to require an 'Authorization: Bearer' token, or bind to a "+
				"loopback address (see README > Securing the HTTP transport)", c.HTTPAddr)
	}

	// Reject ambiguous auth: both app-token and OIDC set without explicit mode
	hasAppToken := c.AppTokenUser != "" && c.AppTokenValue != ""
	hasOIDC := c.OidcAccessToken != ""
	if hasAppToken && hasOIDC && c.AuthMode == "" {
		return fmt.Errorf("both app-token and OIDC credentials are set. Set OCIS_MCP_AUTH_MODE explicitly")
	}

	return nil
}

// validateOAuth checks the settings for per-user OAuth mode.
func (c *Config) validateOAuth() error {
	if c.Transport != "http" {
		return fmt.Errorf("OCIS_MCP_AUTH_MODE=oauth requires OCIS_MCP_TRANSPORT=http")
	}
	if c.HTTPSecret != "" {
		return fmt.Errorf("OCIS_MCP_HTTP_SECRET cannot be combined with OCIS_MCP_AUTH_MODE=oauth: " +
			"callers authenticate with their own OAuth access token; unset OCIS_MCP_HTTP_SECRET")
	}
	if c.AppTokenValue != "" || c.OidcAccessToken != "" {
		return fmt.Errorf("OCIS_MCP_AUTH_MODE=oauth must not be combined with a shared oCIS credential: " +
			"unset OCIS_MCP_APP_TOKEN_VALUE and OCIS_MCP_OIDC_ACCESS_TOKEN")
	}
	if c.OAuthAudience == "" {
		return fmt.Errorf("OCIS_MCP_AUTH_MODE=oauth requires OCIS_MCP_OAUTH_AUDIENCE (the OAuth client ID the MCP client signs in with)")
	}
	for _, v := range []struct{ name, val string }{
		{"OCIS_MCP_OAUTH_ISSUER", c.OAuthIssuer},
		{"OCIS_MCP_PUBLIC_URL", c.PublicURL},
	} {
		if v.val == "" {
			return fmt.Errorf("OCIS_MCP_AUTH_MODE=oauth requires %s", v.name)
		}
		u, err := url.Parse(v.val)
		if err != nil || u.Host == "" {
			return fmt.Errorf("invalid %s %q", v.name, v.val)
		}
		if u.Scheme != "https" && (u.Scheme != "http" || !c.Insecure) {
			return fmt.Errorf("%s must use https (set OCIS_MCP_INSECURE=true to allow http, dev only), got %q", v.name, v.val)
		}
	}
	return nil
}

// ResourceMetadataURL returns the RFC 9728 protected resource metadata URL for PublicURL:
// the well-known path inserted between the host and the resource path.
func (c *Config) ResourceMetadataURL() string {
	u, err := url.Parse(c.PublicURL)
	if err != nil {
		return ""
	}
	u.Path = "/.well-known/oauth-protected-resource" + strings.TrimRight(u.Path, "/")
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}

// PublicOrigin returns the scheme and host of PublicURL, e.g. https://mcp.example.com.
func (c *Config) PublicOrigin() string {
	u, err := url.Parse(c.PublicURL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ResourceMetadataPath returns the path part of ResourceMetadataURL, for routing.
func (c *Config) ResourceMetadataPath() string {
	u, err := url.Parse(c.ResourceMetadataURL())
	if err != nil {
		return ""
	}
	return u.Path
}

func selectAuthMode(cfg *Config) string {
	if cfg.AuthMode != "" {
		return cfg.AuthMode
	}
	if cfg.AppTokenUser != "" && cfg.AppTokenValue != "" {
		return "app-token"
	}
	if cfg.OidcAccessToken != "" {
		return "oidc"
	}
	return "none"
}

// NewHTTPClient creates a configured *http.Client for oCIS API calls.
func (c *Config) NewHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if c.TLSSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	return &http.Client{
		Timeout:   c.HTTPTimeout,
		Transport: transport,
	}
}

// OcisBaseURL returns the base URL with trailing slash stripped.
func (c *Config) OcisBaseURL() string {
	return strings.TrimRight(c.OcisURL, "/")
}

// HTTPAuthEnabled reports whether the HTTP transport requires a bearer token.
func (c *Config) HTTPAuthEnabled() bool {
	return c.HTTPSecret != ""
}

// IsLoopbackBind reports whether HTTPAddr binds only the loopback interface.
func (c *Config) IsLoopbackBind() bool {
	return isLoopbackHost(c.HTTPAddr)
}

// isLoopbackHost reports whether a "host:port" (or bare host) listen address binds only
// the loopback interface. A bare port (e.g. ":8090") or an unresolved hostname is treated
// as non-loopback (fail safe).
func isLoopbackHost(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	switch host {
	case "":
		return false
	case "localhost":
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

func envBool(key string) bool {
	v := os.Getenv(key)
	b, _ := strconv.ParseBool(v)
	return b
}
