package admin

import (
	"fmt"
	"html/template"
	"time"
)

type dashboardData struct {
	Admin    string
	Now      time.Time
	Overview Overview
	tracker  *Tracker
}

// Active reports whether a session counts as connected right now.
func (d dashboardData) Active(s Session) bool { return d.tracker.IsActive(s, d.Now) }

// Ago renders a time relative to the page's render time.
func (d dashboardData) Ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	s := d.Now.Sub(t)
	switch {
	case s < time.Minute:
		return "just now"
	case s < time.Hour:
		return fmt.Sprintf("%dm ago", int(s.Minutes()))
	case s < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(s.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(s.Hours()/24))
	}
}

var funcs = template.FuncMap{
	"short": func(id string) string {
		if len(id) > 8 {
			return id[:8] + "…"
		}
		return id
	},
	"ms":       func(d time.Duration) int64 { return d.Milliseconds() },
	"clock":    func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") },
	"describe": Describe,
}

const styles = `
:root { color-scheme: light dark; --bg:#f6f7f9; --card:#fff; --fg:#1d2330; --muted:#677084; --line:#e3e6eb; --ok:#1a7f4b; --bad:#b42318; --accent:#2457c5; }
@media (prefers-color-scheme: dark) { :root { --bg:#12151b; --card:#1b1f27; --fg:#e7eaf0; --muted:#9aa3b5; --line:#2b313c; --ok:#4cc38a; --bad:#f97066; --accent:#7ea6ff; } }
* { box-sizing: border-box; }
body { margin:0; font:14px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif; background:var(--bg); color:var(--fg); }
header { display:flex; justify-content:space-between; align-items:center; padding:14px 24px; border-bottom:1px solid var(--line); background:var(--card); }
header h1 { font-size:16px; margin:0; font-weight:600; }
header .who { color:var(--muted); }
header a { color:var(--accent); margin-left:12px; text-decoration:none; }
main { max-width:1200px; margin:0 auto; padding:24px; }
.stats { display:grid; grid-template-columns:repeat(auto-fit,minmax(160px,1fr)); gap:12px; margin-bottom:24px; }
.stat { background:var(--card); border:1px solid var(--line); border-radius:8px; padding:14px 16px; }
.stat .n { font-size:24px; font-weight:600; font-variant-numeric:tabular-nums; }
.stat .l { color:var(--muted); font-size:12px; text-transform:uppercase; letter-spacing:.04em; }
section { background:var(--card); border:1px solid var(--line); border-radius:8px; margin-bottom:24px; overflow:hidden; }
section h2 { font-size:14px; margin:0; padding:12px 16px; border-bottom:1px solid var(--line); }
section p.note { margin:0; padding:10px 16px; color:var(--muted); font-size:12px; border-bottom:1px solid var(--line); }
table { width:100%; border-collapse:collapse; }
th, td { text-align:left; padding:8px 16px; border-bottom:1px solid var(--line); vertical-align:top; }
th { color:var(--muted); font-weight:500; font-size:12px; }
tr:last-child td { border-bottom:none; }
td.num { font-variant-numeric:tabular-nums; }
.dot { display:inline-block; width:8px; height:8px; border-radius:50%; margin-right:6px; background:var(--muted); }
.dot.on { background:var(--ok); }
.bad { color:var(--bad); }
.ok { color:var(--ok); }
.muted { color:var(--muted); }
code { font-size:12px; }
.empty { padding:16px; color:var(--muted); }
.nw { white-space:nowrap; }
.types { display:block; color:var(--muted); font-size:12px; margin-top:2px; }
.types code { font-size:11px; }
.msg { max-width:460px; margin:12vh auto; background:var(--card); border:1px solid var(--line); border-radius:8px; padding:24px; }
.msg h1 { font-size:18px; margin-top:0; }
.msg a { color:var(--accent); }
`

var dashboardTmpl = template.Must(template.New("dashboard").Funcs(funcs).Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="30">
<title>oCIS MCP Server: connections</title>
<style>` + styles + `</style></head>
<body>
<header><h1>oCIS MCP Server: connections</h1>
<div><span class="who">Signed in as {{.Admin}}</span><a href="/admin/logout">Sign out</a></div></header>
<main>
<div class="stats">
  <div class="stat"><div class="n">{{.Overview.Active}}</div><div class="l">Connected now</div></div>
  <div class="stat"><div class="n">{{len .Overview.Users}}</div><div class="l">Users (24h)</div></div>
  <div class="stat"><div class="n">{{len .Overview.Sessions}}</div><div class="l">Sessions (24h)</div></div>
  <div class="stat"><div class="n">{{len .Overview.Calls}}</div><div class="l">Recent tool calls</div></div>
</div>

<section><h2>Users</h2>
{{if .Overview.Users}}<table>
<tr><th>User</th><th>Clients</th><th>Sessions</th><th>Requests</th><th>Tool calls</th><th>Most used tools</th><th>Last seen</th></tr>
{{range .Overview.Users}}<tr>
<td><span class="dot{{if .ActiveSessions}} on{{end}}"></span>{{.User}}</td>
<td>{{range $i, $c := .Clients}}{{if $i}}, {{end}}{{$c}}{{else}}<span class="muted">unknown</span>{{end}}</td>
<td class="num">{{.ActiveSessions}} active / {{.Sessions}}</td>
<td class="num">{{.Requests}}</td>
<td class="num">{{.ToolCalls}}{{if .Errors}} <span class="bad">({{.Errors}} failed)</span>{{end}}</td>
<td>{{range $i, $t := .TopTools}}{{if $i}}, {{end}}<code>{{$t.Tool}}</code> {{$t.Count}}{{else}}<span class="muted">none</span>{{end}}</td>
<td>{{$.Ago .LastSeen}}</td>
</tr>{{end}}
</table>{{else}}<div class="empty">No connections in the last 24 hours.</div>{{end}}
</section>

<section><h2>Sessions</h2>
<p class="note">One row per MCP connection. "Client" is what the app reported when it connected. A session counts as connected while it has made a request within the idle timeout. Requests are broken down by type below each count.</p>
{{if .Overview.Sessions}}<table>
<tr><th>User</th><th>Client</th><th>Protocol</th><th>Session</th><th>Started</th><th>Last seen</th><th>Requests</th><th>Tool calls</th></tr>
{{range .Overview.Sessions}}<tr>
<td class="nw"><span class="dot{{if $.Active .}} on{{end}}"></span>{{if .User}}{{.User}}{{else}}<span class="muted">unknown</span>{{end}}</td>
<td class="nw">{{if .Client}}{{.Client}} <span class="muted">{{.ClientVersion}}</span>{{else}}<span class="muted">unknown</span>{{end}}</td>
<td class="nw"><code>{{.Protocol}}</code></td>
<td class="nw"><code>{{short .ID}}</code></td>
<td class="nw">{{$.Ago .Started}}</td>
<td class="nw">{{$.Ago .LastSeen}}</td>
<td class="num">{{.Requests}}<span class="types">{{range $i, $m := .RequestTypes}}{{if $i}} · {{end}}<code>{{$m.Method}}</code> {{$m.Count}}{{end}}</span></td>
<td class="num">{{.ToolCalls}}{{if .Errors}} <span class="bad">({{.Errors}} failed)</span>{{end}}</td>
</tr>{{end}}
</table>{{else}}<div class="empty">No sessions yet.</div>{{end}}
</section>

<section><h2>Request types (24h)</h2>
<p class="note">Every message apps sent, across all sessions. Only <code>tools/call</code> means Claude actually used oCIS; the rest is connecting, discovering what is available and keep-alives.</p>
{{if .Overview.Methods}}<table>
<tr><th>Type</th><th>Count</th><th>What it means</th></tr>
{{range .Overview.Methods}}<tr>
<td><code>{{.Method}}</code></td>
<td class="num">{{.Count}}</td>
<td>{{with describe .Method}}{{.}}{{else}}<span class="muted">-</span>{{end}}</td>
</tr>{{end}}
</table>{{else}}<div class="empty">No requests yet.</div>{{end}}
</section>

<section><h2>Recent tool calls</h2>
<p class="note">Tool names and outcomes only. Arguments, file names and results are never recorded.</p>
{{if .Overview.Calls}}<table>
<tr><th>Time</th><th>User</th><th>Client</th><th>Tool</th><th>Result</th><th>Duration</th></tr>
{{range .Overview.Calls}}<tr>
<td title="{{clock .Time}}">{{$.Ago .Time}}</td>
<td>{{if .User}}{{.User}}{{else}}<span class="muted">unknown</span>{{end}}</td>
<td>{{if .Client}}{{.Client}}{{else}}<span class="muted">unknown</span>{{end}}</td>
<td><code>{{.Tool}}</code></td>
<td>{{if .OK}}<span class="ok">ok</span>{{else}}<span class="bad">failed</span>{{end}}</td>
<td class="num">{{ms .Duration}} ms</td>
</tr>{{end}}
</table>{{else}}<div class="empty">No tool calls yet.</div>{{end}}
</section>
<p class="muted">Kept in memory for 24 hours and cleared when the server restarts. Page refreshes every 30 seconds. Rendered {{clock .Now}}.</p>
</main></body></html>`))

var messageTmpl = template.Must(template.New("message").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title><style>` + styles + `</style></head>
<body><div class="msg"><h1>{{.Title}}</h1><p>{{.Message}}</p>
{{if .SignIn}}<p><a href="/admin/login">Sign in</a></p>{{end}}</div></body></html>`))
