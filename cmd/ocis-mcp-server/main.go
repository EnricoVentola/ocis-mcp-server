package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/owncloud/ocis-mcp-server/internal/admin"
	"github.com/owncloud/ocis-mcp-server/internal/client"
	"github.com/owncloud/ocis-mcp-server/internal/config"
	"github.com/owncloud/ocis-mcp-server/internal/middleware"
	"github.com/owncloud/ocis-mcp-server/internal/oauth"
	"github.com/owncloud/ocis-mcp-server/internal/toolgate"
	"github.com/owncloud/ocis-mcp-server/internal/tools"
)

// version is set at build time via -ldflags "-X main.version=..."
var version = "dev"

// mcpSessionTimeout closes HTTP sessions idle for this long, so abandoned connector sessions
// do not accumulate. Clients start a new session when theirs has expired.
const mcpSessionTimeout = time.Hour

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("configuration error", "error", err)
		os.Exit(1)
	}

	initLogger(cfg.LogLevel)

	if cfg.TLSSkipVerify {
		slog.Warn("TLS certificate verification is disabled (OCIS_MCP_TLS_SKIP_VERIFY=true)")
	}
	if cfg.Insecure {
		slog.Warn("insecure mode enabled — plaintext HTTP allowed (OCIS_MCP_INSECURE=true)")
	}

	ocisClient := client.New(cfg)

	server := mcp.NewServer(
		&mcp.Implementation{
			Name:    "ocis-mcp-server",
			Version: version,
		},
		&mcp.ServerOptions{Instructions: tools.ServerInstructions},
	)

	tools.RegisterAll(server, ocisClient, cfg)

	// Tools an administrator switched off in the dashboard. Loaded before any middleware is
	// installed so the catalog listing is neither filtered nor logged; a damaged settings file
	// stops startup rather than silently re-enabling tools.
	gate, err := toolgate.New(server, cfg.StateDir)
	if err != nil {
		slog.Error("loading tool settings", "error", err)
		os.Exit(1)
	}
	if err := gate.LoadCatalog(context.Background()); err != nil {
		slog.Error("listing tools", "error", err)
		os.Exit(1)
	}
	if err := gate.CheckWritable(); err != nil {
		slog.Warn("OCIS_MCP_STATE_DIR is not writable: tool settings changed in the dashboard cannot be saved",
			"dir", cfg.StateDir, "error", err)
	}
	server.AddReceivingMiddleware(gate.Middleware())
	server.AddReceivingMiddleware(middleware.LogRequests(cfg.AppTokenUser))

	var tracker *admin.Tracker
	if cfg.AdminUI {
		tracker = admin.NewTracker(mcpSessionTimeout)
		server.AddReceivingMiddleware(tracker.Middleware())
	}

	slog.Info("starting ocis-mcp-server",
		"version", version,
		"transport", cfg.Transport,
		"ocis_url", cfg.OcisBaseURL(),
		"auth_mode", cfg.AuthMode,
	)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	switch cfg.Transport {
	case "stdio":
		if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
			slog.Error("stdio server error", "error", err)
			os.Exit(1)
		}
	case "http":
		runHTTP(ctx, server, cfg, ocisClient, tracker, gate)
	}
}

// mountOAuth serves /mcp as an OAuth protected resource: callers present an access token
// from the issuer oCIS trusts (e.g. Authentik), which is verified and then forwarded to oCIS
// so each tool call runs as that user. Clients discover the issuer through the RFC 9728
// metadata document advertised in the 401 WWW-Authenticate challenge.
func mountOAuth(mux *http.ServeMux, server *mcp.Server, handler http.Handler, cfg *config.Config) *oauth.Verifier {
	verifier := oauth.NewVerifier(cfg.OAuthIssuer, cfg.OAuthAudience, cfg.NewHTTPClient())
	server.AddReceivingMiddleware(oauth.ForwardToken())

	// Log why a presented token was rejected; the token itself is never logged. Requests
	// without any token (the normal first step of OAuth discovery) are not logged.
	verify := func(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
		info, err := verifier.Verify(ctx, token, r)
		if err != nil {
			slog.Warn("OAuth token rejected", "reason", err.Error(), "client", middleware.ClientIP(r))
		}
		return info, err
	}
	requireToken := auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: cfg.ResourceMetadataURL(),
		ClockSkew:           30 * time.Second,
	})
	mux.Handle("/mcp", middleware.SecurityHeaders(requireToken(handler)))

	metadata := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               cfg.PublicURL,
		AuthorizationServers:   []string{cfg.OAuthIssuer},
		ScopesSupported:        cfg.OAuthScopes,
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "oCIS MCP Server",
	})
	mux.Handle(cfg.ResourceMetadataPath(), metadata)
	// Some clients look for the metadata at the root well-known path only.
	if cfg.ResourceMetadataPath() != "/.well-known/oauth-protected-resource" {
		mux.Handle("/.well-known/oauth-protected-resource", metadata)
	}

	slog.Info("per-user OAuth enabled",
		"issuer", cfg.OAuthIssuer,
		"client_id", cfg.OAuthAudience,
		"resource", cfg.PublicURL,
		"resource_metadata", cfg.ResourceMetadataURL())
	return verifier
}

func runHTTP(ctx context.Context, server *mcp.Server, cfg *config.Config, ocisClient *client.Client, tracker *admin.Tracker, gate *toolgate.Gate) {
	handler := mcp.NewStreamableHTTPHandler(
		func(_ *http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{SessionTimeout: mcpSessionTimeout},
	)

	mux := http.NewServeMux()
	if cfg.AuthMode == "oauth" {
		verifier := mountOAuth(mux, server, handler, cfg)
		if tracker != nil {
			ui := admin.NewUI(verifier, ocisClient, tracker, gate, cfg.NewHTTPClient(), cfg.PublicOrigin())
			ui.Register(mux)
			slog.Info("admin dashboard enabled: sign-in requires the oCIS Admin role",
				"url", cfg.PublicOrigin()+"/admin", "redirect_uri", ui.RedirectURI())
		}
	} else {
		// Authenticate every /mcp request with a bearer token (no-op when no secret is set;
		// config validation forbids that on a non-loopback bind), then add security headers.
		mux.Handle("/mcp", middleware.SecurityHeaders(middleware.RequireBearer(cfg.HTTPSecret)(handler)))
	}

	addr := cfg.HTTPAddr
	if !cfg.IsLoopbackBind() {
		slog.Warn("HTTP server bound to a non-loopback interface — ensure this is intentional and network-restricted",
			"addr", addr)
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Error("failed to listen", "addr", addr, "error", err)
		os.Exit(1)
	}
	slog.Info("HTTP transport listening", "addr", addr, "authenticated", cfg.HTTPAuthEnabled() || cfg.AuthMode == "oauth")
	if !cfg.HTTPAuthEnabled() && cfg.AuthMode != "oauth" {
		slog.Warn("HTTP transport is UNAUTHENTICATED (OCIS_MCP_HTTP_SECRET not set): any client that can reach this address can invoke every tool with the server's oCIS credentials. Set OCIS_MCP_HTTP_SECRET to require an 'Authorization: Bearer' token.",
			"addr", addr)
	}

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		slog.Info("shutting down HTTP server")
		_ = srv.Close()
	}()

	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		slog.Error("HTTP server error", "error", err)
		os.Exit(1)
	}
}

func initLogger(level string) {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	slog.SetDefault(logger)
}
