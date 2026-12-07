# oCIS MCP Server

<!-- OSPO-managed README | Generated: 2026-04-16 | v2 -->

[![License](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](LICENSE) [![ownCloud OSPO](https://img.shields.io/badge/OSPO-ownCloud-blue)](https://kiteworks.com/opensource) [![Docker Hub](https://img.shields.io/docker/pulls/owncloud)](https://hub.docker.com/r/owncloud/ocis-mcp-server)

A standalone Model Context Protocol (MCP) server written in Go that exposes ownCloud Infinite Scale as a set of 80+ AI-accessible tools. It enables AI assistants such as Claude, Ollama, and other MCP-compatible clients to manage oCIS users, groups, spaces, files, shares, and more through natural language, communicating exclusively over the public oCIS APIs (LibreGraph, WebDAV, OCS).

## Getting Started

See the **[Getting Started Guide](GETTING_STARTED.md)** for a full walkthrough.

### Quick Setup

```bash
# Build
make build

# Configure
export OCIS_URL=https://your-ocis-instance.example.com
export OCIS_ACCESS_TOKEN=your-token

# Run
./ocis-mcp-server
```

### Docker

```bash
make docker-build
docker run -e OCIS_URL=... -e OCIS_ACCESS_TOKEN=... owncloud/ocis-mcp-server
```

### Run Tests

```bash
make test
make lint
```

## Documentation

- [Getting Started Guide](GETTING_STARTED.md)
- [MCP Protocol](https://modelcontextprotocol.io/)
- [oCIS Developer Documentation](https://owncloud.dev/)

## Part of ownCloud Infinite Scale

This MCP server is an external integration for [oCIS](https://github.com/owncloud/ocis). It communicates over the public API surface and has no dependency on oCIS internals, allowing independent versioning and release cycles.

[![Docker Hub](https://img.shields.io/docker/v/owncloud/ocis-mcp-server?label=Docker%20Hub&logo=docker&sort=semver)](https://hub.docker.com/r/owncloud/ocis-mcp-server)

## Tool Inventory

The server exposes 80 tools in 13 categories:

| Category | Tools | Examples |
|---|---|---|
| **Users** | 6 | `ocis_list_users`, `ocis_create_user`, `ocis_get_me` |
| **Groups** | 7 | `ocis_list_groups`, `ocis_create_group`, `ocis_add_group_member` |
| **Spaces** | 14 | `ocis_list_spaces`, `ocis_create_space`, `ocis_invite_to_space` |
| **Files** | 14 | `ocis_list_files`, `ocis_upload_file`, `ocis_download_file`, `ocis_move_file` |
| **Shares** | 11 | `ocis_create_share`, `ocis_create_link`, `ocis_list_shared_by_me` |
| **Search** | 2 | `ocis_search`, `ocis_search_by_tag` |
| **Notifications** | 2 | `ocis_list_notifications`, `ocis_delete_notification` |
| **Settings** | 3 | `ocis_list_roles`, `ocis_assign_role` |
| **App Tokens** | 3 | `ocis_list_app_tokens`, `ocis_create_app_token` |
| **Admin** | 4 | `ocis_health_check`, `ocis_get_version`, `ocis_get_capabilities` |
| **Education** | 5 | `ocis_list_education_schools`, `ocis_create_education_user` |
| **OCM** | 4 | `ocis_ocm_create_share`, `ocis_ocm_list_received` |
| **Workflows** | 5 | `ocis_upload_and_share`, `ocis_create_project_space` |

### Authentication

**App Tokens (recommended):** Create in the oCIS web UI under Settings > Security > App tokens.

```bash
export OCIS_MCP_OCIS_URL="https://ocis.example.com"
export OCIS_MCP_APP_TOKEN_USER="admin"
export OCIS_MCP_APP_TOKEN_VALUE="<token>"
```

**Per-user OAuth (HTTP transport):** each caller signs in at your identity provider (e.g.
Authentik) and acts as themselves in oCIS. See
[Per-user sign-in with Authentik](#per-user-sign-in-with-authentik-oauth).

**OIDC (alternative):**

```bash
export OCIS_MCP_AUTH_MODE="oidc"
export OCIS_MCP_OIDC_ACCESS_TOKEN="<access-token>"
```

### Key Environment Variables

| Variable | Required | Description |
|---|---|---|
| `OCIS_MCP_OCIS_URL` | Yes | Base URL of the oCIS instance |
| `OCIS_MCP_TRANSPORT` | No | `stdio` (default) or `http` |
| `OCIS_MCP_HTTP_ADDR` | No | Listen address for HTTP transport (default `127.0.0.1:8090`) |
| `OCIS_MCP_HTTP_SECRET` | No* | Shared secret required as `Authorization: Bearer <secret>` on `/mcp`. *Required when the HTTP transport binds a non-loopback address. |
| `OCIS_MCP_AUTH_MODE` | No | `app-token`, `oidc` or `oauth` (default: detected from the credentials set) |
| `OCIS_MCP_OAUTH_ISSUER` | oauth | Issuer URL of the OIDC provider oCIS trusts |
| `OCIS_MCP_OAUTH_AUDIENCE` | oauth | OAuth client ID the MCP client signs in with; tokens for other clients are rejected |
| `OCIS_MCP_PUBLIC_URL` | oauth | Public URL of the endpoint, e.g. `https://mcp.example.com/mcp` |
| `OCIS_MCP_ADMIN_UI` | No | `true` enables the [admin dashboard](#admin-dashboard) at `/admin` (oauth mode only) |
| `OCIS_MCP_STATE_DIR` | No | Writable directory (a volume) where dashboard settings such as disabled tools are saved. Unset keeps them in memory |
| `OCIS_MCP_OAUTH_SCOPES` | No | Scopes advertised to clients (default `openid profile email offline_access`) |
| `OCIS_MCP_LOG_LEVEL` | No | `debug`, `info` (default), `warn`, `error`. See [Logging](#logging) |

### Securing the HTTP transport

The HTTP transport runs every tool with the server's configured oCIS credential (often an
admin app token). The `/mcp` endpoint therefore controls the full tool inventory, so it must
not be reachable by untrusted callers.

- **Authenticate callers.** Set `OCIS_MCP_HTTP_SECRET` to a long random value. The server then
  requires `Authorization: Bearer <secret>` on every `/mcp` request and rejects others with
  `401`. Configure your MCP client to send that header.
- **Non-loopback binds require a secret.** When `OCIS_MCP_TRANSPORT=http` binds a non-loopback
  address (for example `0.0.0.0:8090`, a routable IP, or a bare `:8090`) and no
  `OCIS_MCP_HTTP_SECRET` is set, the server refuses to start. Binding the default
  `127.0.0.1:8090` without a secret is allowed but logs a warning, because any local process
  could otherwise drive the tools.
- **Terminate TLS and restrict the network.** Front the server with TLS (a reverse proxy) and
  limit reachability with firewall / network policy; do not expose `/mcp` directly to the
  internet.
- **Prefer `stdio`** (the default) for single-client, local use such as Claude Desktop — it has
  no network listener.
- **There is no per-caller authorization.** `OCIS_MCP_HTTP_SECRET` gates access to the endpoint,
  not to individual tools or accounts. Every caller who presents a valid bearer token gets the
  full tool inventory running with the one oCIS credential configured on the server — if that
  credential is an admin app token, every caller effectively has admin access. Do not put this
  behind a gateway that forwards a shared secret to multiple end users unless you're comfortable
  granting all of them that credential's privileges.
- **Credential rotation requires a restart.** The configured app token or OIDC access token is
  read once at startup; there is no hot-reload. If it expires or is revoked, every tool call
  starts failing with an authentication error from oCIS until the process is restarted with a
  fresh credential. Factor the resulting downtime into how short you make the app token's TTL.

### Remote deployment for claude.ai (Traefik / Portainer)

[`docker-compose.yml`](docker-compose.yml) runs the HTTP transport behind an existing Traefik v3
reverse proxy, for example as a Portainer stack. Fill in [`.env.example`](.env.example) (or
set the same variables in Portainer), deploy, then add a custom connector in claude.ai with
URL `https://<MCP_DOMAIN>/mcp` and API key auth (`Authorization: Bearer`) set to
`OCIS_MCP_HTTP_SECRET`. The stack publishes no host ports, routes only `/mcp`, and allows only
[Anthropic's outbound IP ranges](https://platform.claude.com/docs/en/api/ip-addresses) by
default. Use a dedicated non-admin oCIS user for the app token.

### Per-user sign-in with Authentik (OAuth)

With `OCIS_MCP_AUTH_MODE=oauth` the server holds no oCIS credential. Each person who adds the
connector signs in at the identity provider oCIS already uses, and every tool call runs in oCIS
as that person, with their permissions. To run [`docker-compose.yml`](docker-compose.yml) this
way, switch its environment to the oauth variables below, build the image from this repository
(OAuth mode is not in a published image yet) and route `/.well-known/oauth-protected-resource`
as well as `/mcp`.

How it works: `/mcp` answers unauthenticated requests with `401` and a `WWW-Authenticate`
header pointing at `/.well-known/oauth-protected-resource/mcp` ([RFC 9728](https://datatracker.ietf.org/doc/rfc9728)),
which names your Authentik issuer. The client signs the user in there and sends the access
token on every request. The server accepts a token only if it is a JWT from that issuer,
issued to `OCIS_MCP_OAUTH_AUDIENCE`, not expired, and accepted by the issuer's userinfo
endpoint (re-checked at least every 60 seconds, so revocation takes effect quickly). It then
forwards the token to oCIS, which applies the user's own permissions.

**1. Authentik.** oCIS only accepts tokens from its own issuer: a separate Authentik provider
has a different issuer and signing key, so oCIS would reject its tokens. Use the OAuth2/OpenID
provider oCIS's web client already signs in with (Applications > Providers):

- Copy its **OpenID Configuration Issuer** (ends in `/application/o/<slug>/`, the same value as
  oCIS's `OCIS_OIDC_ISSUER`) to `OCIS_MCP_OAUTH_ISSUER`, and its **Client ID** to
  `OCIS_MCP_OAUTH_AUDIENCE`.
- Add claude.ai's OAuth callback URL to its **Redirect URIs**. claude.ai shows the URL when you
  add the connector; at the time of writing it is `https://claude.ai/api/mcp/auth_callback`.
- Keep the `openid`, `profile`, `email` and `offline_access` scope mappings selected
  (`offline_access` lets claude.ai refresh tokens instead of asking users to sign in again).
- claude.ai exchanges the sign-in code from Anthropic's servers, so Authentik's token endpoint
  must be reachable from the internet (it already is if oCIS's desktop and mobile apps work
  remotely).

**2. Server.** Set `OCIS_MCP_AUTH_MODE=oauth`, `OCIS_MCP_TRANSPORT=http`,
`OCIS_MCP_OAUTH_ISSUER`, `OCIS_MCP_OAUTH_AUDIENCE` and `OCIS_MCP_PUBLIC_URL`. Leave
`OCIS_MCP_HTTP_SECRET` and the app-token / OIDC token variables unset: the server refuses to
start if a shared credential is configured in this mode. Your reverse proxy must route both
`/mcp` and `/.well-known/oauth-protected-resource` to the server.

**3. claude.ai.** Add a custom connector with URL `OCIS_MCP_PUBLIC_URL`, choose OAuth with your
own client, and enter the client ID (plus the client secret only if the Authentik provider is
confidential). Authentik does not offer dynamic client registration, so automatic registration
will not work.

Security notes:

- The server forwards each caller's token to oCIS (and only to `OCIS_MCP_OCIS_URL`). The MCP
  authorization spec prefers tokens issued for the MCP server itself and exchanged for an
  upstream token; Authentik offers no such exchange here, so the audience check above is what
  stops tokens issued to other applications from being used.
- Anyone who can sign in at Authentik and use oCIS can use the connector with their own
  permissions. Restrict access with an Authentik policy on the application if needed.

### Reading office documents

`ocis_download_file` and `ocis_find_and_download` return the text of Word, Excel and PowerPoint
files (`.docx`, `.xlsx`, `.pptx`) and their OpenDocument equivalents (`.odt`, `.ods`, `.odp`),
extracted with the Go standard library only. Headings, list items, table cells and sheet or slide
boundaries are kept as plain-text structure; formatting and images are dropped. The result's
`extracted_from` field names the format. Documents up to 20 MiB are read, and up to 100 KiB of
text is returned. Legacy binary formats (`.doc`, `.xls`, `.ppt`) and PDF are not extracted.

### Opening files in oCIS (`web_url`, `app_url`)

File results from `ocis_list_files`, `ocis_get_file_info`, `ocis_get_resource_by_id`,
`ocis_search`, `ocis_search_by_tag`, `ocis_download_file` and `ocis_find_and_download` carry
links the user can open in a browser where they are signed in to oCIS. The server's
instructions tell the model to offer them.

- `web_url` (every item): the permanent oCIS link, `<oCIS URL>/f/<file ID>`. A folder opens;
  a file opens in oCIS Web's built-in viewer if there is one (PDFs, images) and is otherwise
  shown selected in its folder. It does not reliably open office documents in an external
  editor such as ONLYOFFICE; `app_url` does that.
- `app_url` and `app_name` (files an app can open): open the document directly in the app
  oCIS uses for its type, such as ONLYOFFICE or Collabora: the type's default application,
  or else the first app oCIS lists for it. The link has the format oCIS's own
  `open-with-web` endpoint returns, `<oCIS URL>/external?app=…&contextRouteName=…&fileId=…`.
  Which apps handle which types comes from `GET /app/list`, cached for five minutes.
- Neither link downloads a file by itself, creates a share or changes anything in oCIS, and
  both show only what the user's oCIS permissions allow.
- `web_url` comes from oCIS (`oc:privatelink`), so it uses oCIS's public URL, and `app_url`
  uses the same base. If a response lacks the private link, both are built from
  `OCIS_MCP_OCIS_URL`, which must then be the address users open oCIS at.

### Admin dashboard

With `OCIS_MCP_ADMIN_UI=true` (oauth mode only) the server serves a dashboard at
`/admin` showing who is connected: users, the client each connection reported (e.g. `claude-ai`),
sessions, and recent tool calls with outcome and duration. Tool arguments, file names and results
are never recorded. Data is kept in memory for 24 hours and is lost on restart.

Sign-in uses the same identity provider and client ID as the connector (authorization code flow
with PKCE). After sign-in the server asks oCIS, **with the signed-in user's own token**, whether
they hold the oCIS **Admin** role; anyone else is refused. A dashboard sign-in lasts one hour;
the role is checked at each sign-in.

Setup:

1. Add `https://<your-mcp-host>/admin/callback` to the identity provider's redirect URIs for the
   client in `OCIS_MCP_OAUTH_AUDIENCE` (the startup log prints the exact URI).
2. Route `/admin` to the server in your reverse proxy (the bundled `docker-compose.yml` does).
3. If you restrict `/mcp` to Anthropic's IP ranges at a firewall or CDN, exempt `/admin`, or
   allow your own IP: admins open the dashboard from their browser.

**Switching tools off.** The dashboard's **Tools** page lists every tool with its kind
(read-only, changes data, destructive) and an Enable/Disable button. A disabled tool is removed
from every user's tool list and calls to it are refused immediately, even from apps holding an old
list. Connected apps are sent a tool-list-changed notification, but apps such as claude.ai keep
the tool list they fetched at the start of a conversation, so the change shows up in their next
conversation. Enabled tools still only do what each user's own
oCIS permissions allow. Changes are saved to `OCIS_MCP_STATE_DIR/tools.json` (the bundled
`docker-compose.yml` mounts a named volume at `/data`); without it they are lost on restart. If
that file exists but cannot be read, the server refuses to start rather than re-enabling every
tool. The file also applies when the dashboard is off, and each change is logged with the admin's
name. Buttons are protected by a per-session CSRF token and an Origin check.

HTTP sessions idle for an hour are now closed (clients reconnect automatically), which also
bounds the dashboard's "connected now" count.

### Logging

Logs go to stderr in logfmt. Tokens, secrets, tool arguments and file contents are never logged.

| Level | What is logged |
|---|---|
| `info` | Each tool call: tool name, user, duration. Failed calls and rejected OAuth tokens (with the reason) at `warn` |
| `debug` | Also every other MCP request, each oCIS API request (method, path, status, duration) and OAuth token verification |

### MCP Resources and Prompts

5 read-only resources (`ocis://capabilities`, `ocis://version`, `ocis://sharing-roles`, `ocis://drive-types`, `ocis://auth-mode`) and 4 guided workflow prompts (`ocis_onboard_user`, `ocis_migrate_files`, `ocis_audit_space`, `ocis_share_report`).

## Community & Support

**[Star](https://github.com/owncloud/ocis-mcp-server)** this repo and **Watch** for release notifications!

- [ownCloud Website](https://owncloud.com)
- [Community Discussions](https://github.com/orgs/owncloud/discussions)
- [Matrix Chat](https://app.element.io/#/room/#owncloud:matrix.org)
- [Documentation](https://doc.owncloud.com)
- [Enterprise Support](https://owncloud.com/contact-us/)
- [OSPO Home](https://kiteworks.com/opensource)

## Contributing

We welcome contributions! Please read the [Contributing Guidelines](CONTRIBUTING.md)
and our [Code of Conduct](CODE_OF_CONDUCT.md) before getting started.

### Workflow

- **Rebase Early, Rebase Often!** We use a rebase workflow. Always rebase on the target branch before submitting a PR.
- **Dependabot**: Automated dependency updates are managed via Dependabot. Review and merge dependency PRs promptly.
- **Signed Commits**: All commits **must** be PGP/GPG signed. See [GitHub's signing guide](https://docs.github.com/en/authentication/managing-commit-signature-verification).
- **DCO Sign-off**: Every commit must carry a `Signed-off-by` line:
  ```
  git commit -s -S -m "your commit message"
  ```
- **GitHub Actions Policy**: Workflows may only use actions that are (a) owned by `owncloud`, (b) created by GitHub (`actions/*`), or (c) verified in the GitHub Marketplace.

## Security

**Do not open a public GitHub issue for security vulnerabilities.**

Report vulnerabilities at **<https://security.owncloud.com>** -- see [SECURITY.md](SECURITY.md).

Bug bounty: [YesWeHack ownCloud Program](https://yeswehack.com/programs/owncloud-bug-bounty-program)

## License

This project is licensed under the [Apache-2.0](LICENSE).

## About the ownCloud OSPO

The [Kiteworks Open Source Program Office](https://kiteworks.com/opensource), operating under
the [ownCloud](https://owncloud.com) brand, launched on May 5, 2026, to steward the open source
ecosystem around ownCloud's products. The OSPO ensures transparent governance, license compliance,
community health, and sustainable collaboration between the open source community and
[Kiteworks](https://www.kiteworks.com), which acquired ownCloud in 2023.

- **OSPO Home**: <https://kiteworks.com/opensource>
- **GitHub**: <https://github.com/owncloud>
- **ownCloud**: <https://owncloud.com>

For questions about the OSPO or licensing, contact ospo@kiteworks.com.

> **License status:** This repository is already licensed under Apache-2.0 -- the OSPO target license.
> No migration is required.
