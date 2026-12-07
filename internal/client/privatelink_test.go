package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrivateLink(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		fileID  string
		want    string
	}{
		{
			name:    "oCIS resource ID",
			baseURL: "https://ocis.example.com",
			fileID:  "storage-1$space-1!opaque-1",
			want:    "https://ocis.example.com/f/storage-1$space-1%21opaque-1",
		},
		{
			name:    "trailing slash on the base URL",
			baseURL: "https://ocis.example.com/",
			fileID:  "abc",
			want:    "https://ocis.example.com/f/abc",
		},
		{
			name:    "oCIS served under a path prefix",
			baseURL: "https://example.com/cloud",
			fileID:  "abc",
			want:    "https://example.com/cloud/f/abc",
		},
		{name: "empty ID", baseURL: "https://ocis.example.com", fileID: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := New(newTestConfig(tt.baseURL))
			if got := c.PrivateLink(tt.fileID); got != tt.want {
				t.Errorf("PrivateLink(%q) = %q, want %q", tt.fileID, got, tt.want)
			}
		})
	}
}

const multistatusWithLink = `<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">
  <d:response>
    <d:href>/dav/spaces/space1/CV.docx</d:href>
    <d:propstat>
      <d:prop>
        <d:resourcetype/>
        <oc:fileid>id-with-link</oc:fileid>
        <oc:privatelink>https://public.example.com/f/id-with-link</oc:privatelink>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
  <d:response>
    <d:href>/dav/spaces/space1/archive.zip</d:href>
    <d:propstat>
      <d:prop>
        <d:resourcetype/>
        <oc:fileid>id-without-link</oc:fileid>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
    <d:propstat>
      <d:prop>
        <oc:privatelink/>
      </d:prop>
      <d:status>HTTP/1.1 404 Not Found</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`

// TestWebURL checks that PROPFIND and search both ask oCIS for oc:privatelink, return it as
// web_url, and build it from the configured oCIS URL when oCIS leaves it out.
func TestWebURL(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(multistatusWithLink))
	}))
	defer srv.Close()
	c := New(newTestConfig(srv.URL))

	calls := map[string]func() (*MultiStatus, error){
		"propfind": func() (*MultiStatus, error) {
			return Propfind(context.Background(), c, "/dav/spaces/space1/", "1")
		},
		"search": func() (*MultiStatus, error) {
			return SearchReport(context.Background(), c, "/dav/spaces/", "cv", 10, 0)
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			bodies = nil
			ms, err := call()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(bodies) != 1 || !strings.Contains(bodies[0], "<oc:privatelink/>") {
				t.Errorf("request does not ask for oc:privatelink: %q", bodies)
			}
			if got, want := ms.Responses[0].ToFileInfo().WebURL, "https://public.example.com/f/id-with-link"; got != want {
				t.Errorf("link from oCIS: web_url = %q, want %q", got, want)
			}
			if got, want := ms.Responses[1].ToFileInfo().WebURL, srv.URL+"/f/id-without-link"; got != want {
				t.Errorf("built link: web_url = %q, want %q", got, want)
			}
		})
	}
}
