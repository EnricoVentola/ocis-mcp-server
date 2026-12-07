package client

import (
	"context"
	"mime"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	// appListTTL is how long the app list is reused. It is server configuration, the same for
	// every user, and changes only when an administrator reconfigures oCIS.
	appListTTL = 5 * time.Minute
	// appListRetry is how long a failed app list lookup is remembered, so a server without
	// app providers does not add a request to every file listing.
	appListRetry = time.Minute
	// appContextRoute is the static contextRouteName oCIS adds to its own open-with-web URLs.
	appContextRoute = "files-spaces-personal"
)

// AppMimeType is one entry of the oCIS app list (GET /app/list): a file type and the apps,
// such as ONLYOFFICE or Collabora, that can open it.
type AppMimeType struct {
	MimeType           string        `json:"mime_type"`
	Ext                string        `json:"ext"`
	DefaultApplication string        `json:"default_application"`
	AppProviders       []AppProvider `json:"app_providers"`
}

// AppProvider is an app that can open a file type.
type AppProvider struct {
	Name string `json:"name"`
}

type appCache struct {
	mu      sync.Mutex
	types   []AppMimeType
	expires time.Time
}

// AppList returns the file types oCIS can open in apps, reusing a recent answer.
func (c *Client) AppList(ctx context.Context) ([]AppMimeType, error) {
	c.apps.mu.Lock()
	defer c.apps.mu.Unlock()
	if time.Now().Before(c.apps.expires) {
		return c.apps.types, nil
	}
	list, err := GetJSON[struct {
		MimeTypes []AppMimeType `json:"mime-types"`
	}](ctx, c, "/app/list", nil)
	if err != nil {
		c.apps.types, c.apps.expires = nil, time.Now().Add(appListRetry)
		return nil, err
	}
	c.apps.types, c.apps.expires = list.MimeTypes, time.Now().Add(appListTTL)
	return c.apps.types, nil
}

// AppFor returns the app oCIS opens a file in, matched by MIME type and then by extension:
// the type's default application, or else the first app listed for it. It returns "" when
// no app handles the type or the app list cannot be read.
func (c *Client) AppFor(ctx context.Context, contentType, name string) string {
	types, err := c.AppList(ctx)
	if err != nil || len(types) == 0 {
		return ""
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mt = ""
	}
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	var byExt *AppMimeType
	for i := range types {
		t := &types[i]
		if len(t.AppProviders) == 0 {
			continue
		}
		if mt != "" && strings.EqualFold(t.MimeType, mt) {
			return appName(t)
		}
		if byExt == nil && ext != "" && strings.EqualFold(t.Ext, ext) {
			byExt = t
		}
	}
	if byExt != nil {
		return appName(byExt)
	}
	return ""
}

func appName(t *AppMimeType) string {
	if t.DefaultApplication != "" {
		for _, p := range t.AppProviders {
			if p.Name == t.DefaultApplication {
				return p.Name
			}
		}
	}
	return t.AppProviders[0].Name
}

// AppURL returns the oCIS Web URL that opens a file in an app, in the format oCIS's own
// open-with-web endpoint returns: <oCIS URL>/external?app=<app>&contextRouteName=...&fileId=<id>.
// webURL, the file's private link, supplies oCIS's public URL; without it OCIS_MCP_OCIS_URL is used.
func (c *Client) AppURL(fileID, app, webURL string) string {
	if fileID == "" || app == "" {
		return ""
	}
	u, err := publicBase(webURL, c.baseURL)
	if err != nil {
		return ""
	}
	u.Path = path.Join(u.Path, "external")
	q := url.Values{}
	q.Set("app", app)
	q.Set("contextRouteName", appContextRoute)
	q.Set("fileId", fileID)
	u.RawQuery = q.Encode()
	return u.String()
}

// publicBase returns oCIS's public URL: the private link webURL (<public URL>/f/<id>) minus
// its last two path segments, or fallback when webURL is not such a link.
func publicBase(webURL, fallback string) (*url.URL, error) {
	if webURL != "" {
		if u, err := url.Parse(webURL); err == nil && path.Base(path.Dir(u.Path)) == "f" {
			u.Path = path.Dir(path.Dir(u.Path))
			if u.Path == "/" {
				u.Path = ""
			}
			u.RawPath, u.RawQuery, u.Fragment = "", "", ""
			return u, nil
		}
	}
	return url.Parse(fallback)
}
