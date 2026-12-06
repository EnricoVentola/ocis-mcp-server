package config

import (
	"os"
	"testing"
	"time"
)

func clearEnv() {
	for _, k := range []string{
		"OCIS_MCP_OCIS_URL", "OCIS_MCP_AUTH_MODE",
		"OCIS_MCP_APP_TOKEN_USER", "OCIS_MCP_APP_TOKEN_VALUE",
		"OCIS_MCP_OIDC_ISSUER", "OCIS_MCP_OIDC_CLIENT_ID", "OCIS_MCP_OIDC_CLIENT_SECRET",
		"OCIS_MCP_OIDC_ACCESS_TOKEN", "OCIS_MCP_EDUCATION_ACCESS_TOKEN",
		"OCIS_MCP_TRANSPORT", "OCIS_MCP_HTTP_ADDR", "OCIS_MCP_HTTP_SECRET", "OCIS_MCP_LOG_LEVEL",
		"OCIS_MCP_INSECURE", "OCIS_MCP_TLS_SKIP_VERIFY", "OCIS_MCP_HTTP_TIMEOUT",
		"OCIS_MCP_OAUTH_ISSUER", "OCIS_MCP_OAUTH_AUDIENCE", "OCIS_MCP_PUBLIC_URL", "OCIS_MCP_OAUTH_SCOPES",
		"OCIS_MCP_ADMIN_UI", "OCIS_MCP_STATE_DIR",
	} {
		_ = os.Unsetenv(k)
	}
}

func TestLoadMinimalConfig(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "admin")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "tok")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.AuthMode != "app-token" {
		t.Errorf("AuthMode = %q, want app-token", cfg.AuthMode)
	}
	if cfg.Transport != "stdio" {
		t.Errorf("Transport = %q, want stdio", cfg.Transport)
	}
	if cfg.HTTPAddr != "127.0.0.1:8090" {
		t.Errorf("HTTPAddr = %q, want 127.0.0.1:8090", cfg.HTTPAddr)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want info", cfg.LogLevel)
	}
	if cfg.HTTPTimeout != 30*time.Second {
		t.Errorf("HTTPTimeout = %v, want 30s", cfg.HTTPTimeout)
	}
}

func TestLoadMissingURL(t *testing.T) {
	clearEnv()
	_, err := Load()
	if err == nil {
		t.Fatal("expected error for missing URL")
	}
}

func TestLoadHTTPWithoutInsecure(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "http://insecure.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "admin")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "tok")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for HTTP without INSECURE")
	}
}

func TestLoadHTTPWithInsecure(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "http://insecure.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "admin")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "tok")
	_ = os.Setenv("OCIS_MCP_INSECURE", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !cfg.Insecure {
		t.Error("expected Insecure=true")
	}
}

func TestLoadInvalidTransport(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "admin")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "tok")
	_ = os.Setenv("OCIS_MCP_TRANSPORT", "grpc")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for invalid transport")
	}
}

func TestLoadAmbiguousAuth(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "admin")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "tok")
	_ = os.Setenv("OCIS_MCP_OIDC_ACCESS_TOKEN", "bearer-token")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for ambiguous auth")
	}
}

func TestLoadExplicitAuthMode(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "admin")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "tok")
	_ = os.Setenv("OCIS_MCP_OIDC_ACCESS_TOKEN", "bearer-token")
	_ = os.Setenv("OCIS_MCP_AUTH_MODE", "oidc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.AuthMode != "oidc" {
		t.Errorf("AuthMode = %q, want oidc", cfg.AuthMode)
	}
}

func TestLoadOIDCAutoDetect(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_OIDC_ACCESS_TOKEN", "bearer-token")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.AuthMode != "oidc" {
		t.Errorf("AuthMode = %q, want oidc", cfg.AuthMode)
	}
}

func TestLoadNoAuth(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.AuthMode != "none" {
		t.Errorf("AuthMode = %q, want none", cfg.AuthMode)
	}
}

func TestLoadCustomTimeout(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_HTTP_TIMEOUT", "60s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.HTTPTimeout != 60*time.Second {
		t.Errorf("HTTPTimeout = %v, want 60s", cfg.HTTPTimeout)
	}
}

func TestLoadInvalidTimeout(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_HTTP_TIMEOUT", "not-a-duration")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for invalid timeout")
	}
}

func TestLoadInvalidURLScheme(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "ftp://ocis.example.com")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for ftp scheme")
	}
}

func TestOcisBaseURL(t *testing.T) {
	cfg := &Config{OcisURL: "https://ocis.example.com/"}
	if got := cfg.OcisBaseURL(); got != "https://ocis.example.com" {
		t.Errorf("OcisBaseURL() = %q, want without trailing slash", got)
	}
}

func TestNewHTTPClient(t *testing.T) {
	cfg := &Config{
		HTTPTimeout:   10 * time.Second,
		TLSSkipVerify: true,
	}
	c := cfg.NewHTTPClient()
	if c.Timeout != 10*time.Second {
		t.Errorf("Timeout = %v, want 10s", c.Timeout)
	}
}

func TestSelectAuthMode(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "explicit overrides",
			cfg:  Config{AuthMode: "custom"},
			want: "custom",
		},
		{
			name: "infer app-token",
			cfg:  Config{AppTokenUser: "u", AppTokenValue: "v"},
			want: "app-token",
		},
		{
			name: "infer oidc",
			cfg:  Config{OidcAccessToken: "tok"},
			want: "oidc",
		},
		{
			name: "none when empty",
			cfg:  Config{},
			want: "none",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectAuthMode(&tt.cfg)
			if got != tt.want {
				t.Errorf("selectAuthMode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnvBool(t *testing.T) {
	tests := []struct {
		val  string
		want bool
	}{
		{"true", true},
		{"false", false},
		{"1", true},
		{"0", false},
		{"", false},
		{"invalid", false},
	}
	for _, tt := range tests {
		t.Run(tt.val, func(t *testing.T) {
			t.Setenv("TEST_BOOL", tt.val)
			if got := envBool("TEST_BOOL"); got != tt.want {
				t.Errorf("envBool(%q) = %v, want %v", tt.val, got, tt.want)
			}
		})
	}
}

func TestLoadHTTPTransport(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_TRANSPORT", "http")
	_ = os.Setenv("OCIS_MCP_HTTP_ADDR", "0.0.0.0:9090")
	// A non-loopback HTTP bind requires an authentication secret.
	_ = os.Setenv("OCIS_MCP_HTTP_SECRET", "test-secret")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Transport != "http" {
		t.Errorf("Transport = %q, want http", cfg.Transport)
	}
	if cfg.HTTPAddr != "0.0.0.0:9090" {
		t.Errorf("HTTPAddr = %q, want 0.0.0.0:9090", cfg.HTTPAddr)
	}
	if !cfg.HTTPAuthEnabled() {
		t.Error("HTTPAuthEnabled() = false, want true")
	}
}

func TestLoadHTTP_NonLoopbackWithoutSecretFails(t *testing.T) {
	addrs := []string{"0.0.0.0:9090", ":9090", "192.0.2.10:9090"}
	for _, addr := range addrs {
		t.Run(addr, func(t *testing.T) {
			clearEnv()
			_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
			_ = os.Setenv("OCIS_MCP_TRANSPORT", "http")
			_ = os.Setenv("OCIS_MCP_HTTP_ADDR", addr)
			if _, err := Load(); err == nil {
				t.Fatalf("expected error for non-loopback http bind %q without OCIS_MCP_HTTP_SECRET", addr)
			}
		})
	}
}

func TestLoadHTTP_LoopbackWithoutSecretAllowed(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:8090", "localhost:8090", "[::1]:8090"} {
		t.Run(addr, func(t *testing.T) {
			clearEnv()
			_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
			_ = os.Setenv("OCIS_MCP_TRANSPORT", "http")
			_ = os.Setenv("OCIS_MCP_HTTP_ADDR", addr)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("loopback bind %q without secret should be allowed, got: %v", addr, err)
			}
			if !cfg.IsLoopbackBind() {
				t.Errorf("IsLoopbackBind() = false for %q, want true", addr)
			}
			if cfg.HTTPAuthEnabled() {
				t.Error("HTTPAuthEnabled() = true, want false (no secret set)")
			}
		})
	}
}

func setOAuthEnv() {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_AUTH_MODE", "oauth")
	_ = os.Setenv("OCIS_MCP_TRANSPORT", "http")
	_ = os.Setenv("OCIS_MCP_HTTP_ADDR", "0.0.0.0:8090")
	_ = os.Setenv("OCIS_MCP_OAUTH_ISSUER", "https://auth.example.com/application/o/ocis/")
	_ = os.Setenv("OCIS_MCP_OAUTH_AUDIENCE", "claude-client")
	_ = os.Setenv("OCIS_MCP_PUBLIC_URL", "https://mcp.example.com/mcp")
}

func TestLoadOAuth_Valid(t *testing.T) {
	setOAuthEnv()
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AuthMode != "oauth" {
		t.Errorf("AuthMode = %q, want oauth", cfg.AuthMode)
	}
	if len(cfg.OAuthScopes) != 4 {
		t.Errorf("default OAuthScopes = %v", cfg.OAuthScopes)
	}
	if got, want := cfg.ResourceMetadataURL(), "https://mcp.example.com/.well-known/oauth-protected-resource/mcp"; got != want {
		t.Errorf("ResourceMetadataURL = %q, want %q", got, want)
	}
	if got, want := cfg.ResourceMetadataPath(), "/.well-known/oauth-protected-resource/mcp"; got != want {
		t.Errorf("ResourceMetadataPath = %q, want %q", got, want)
	}
}

func TestLoadOAuth_Invalid(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{"stdio transport", map[string]string{"OCIS_MCP_TRANSPORT": "stdio"}},
		{"with shared secret", map[string]string{"OCIS_MCP_HTTP_SECRET": "s"}},
		{"with app token", map[string]string{"OCIS_MCP_APP_TOKEN_USER": "a", "OCIS_MCP_APP_TOKEN_VALUE": "t"}},
		{"with static oidc token", map[string]string{"OCIS_MCP_OIDC_ACCESS_TOKEN": "t"}},
		{"missing issuer", map[string]string{"OCIS_MCP_OAUTH_ISSUER": ""}},
		{"missing audience", map[string]string{"OCIS_MCP_OAUTH_AUDIENCE": ""}},
		{"missing public url", map[string]string{"OCIS_MCP_PUBLIC_URL": ""}},
		{"http issuer", map[string]string{"OCIS_MCP_OAUTH_ISSUER": "http://auth.example.com/"}},
		{"http public url", map[string]string{"OCIS_MCP_PUBLIC_URL": "http://mcp.example.com/mcp"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setOAuthEnv()
			for k, v := range tt.env {
				_ = os.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLoadUnknownAuthMode(t *testing.T) {
	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_AUTH_MODE", "oauht")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for unknown auth mode")
	}
}

func TestLoadAdminUI(t *testing.T) {
	setOAuthEnv()
	_ = os.Setenv("OCIS_MCP_ADMIN_UI", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.AdminUI {
		t.Error("AdminUI = false, want true")
	}
	if got := cfg.PublicOrigin(); got != "https://mcp.example.com" {
		t.Errorf("PublicOrigin = %q", got)
	}

	clearEnv()
	_ = os.Setenv("OCIS_MCP_OCIS_URL", "https://ocis.example.com")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_USER", "a")
	_ = os.Setenv("OCIS_MCP_APP_TOKEN_VALUE", "t")
	_ = os.Setenv("OCIS_MCP_ADMIN_UI", "true")
	if _, err := Load(); err == nil {
		t.Error("want error: admin UI without oauth mode")
	}
}
