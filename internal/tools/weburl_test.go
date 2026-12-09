package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/owncloud/ocis-mcp-server/internal/client"
)

const webURLMultistatus = `<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">
  <d:response>
    <d:href>/dav/spaces/s1/CV.txt</d:href>
    <d:propstat>
      <d:prop>
        <d:resourcetype/>
        <d:getcontenttype>text/plain</d:getcontenttype>
        <oc:fileid>s1!cv</oc:fileid>
        <oc:name>CV.txt</oc:name>
        <oc:privatelink>https://cloud.example.com/f/s1!cv</oc:privatelink>
      </d:prop>
      <d:status>HTTP/1.1 200 OK</d:status>
    </d:propstat>
  </d:response>
</d:multistatus>`

const wantWebURL = "https://cloud.example.com/f/s1!cv"

// webURLServer answers PROPFIND and REPORT with webURLMultistatus and GET with the file.
func webURLServer(t *testing.T) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND", "REPORT":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(webURLMultistatus))
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("CV text"))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return client.New(newTestConfig(srv.URL))
}

func TestWebURLInToolOutputs(t *testing.T) {
	c := webURLServer(t)
	ctx := context.Background()
	req := &mcp.CallToolRequest{}

	t.Run("get_file_info", func(t *testing.T) {
		_, out, err := handleGetFileInfo(c)(ctx, req, GetFileInfoInput{SpaceID: "s1", Path: "/CV.txt"})
		if err != nil {
			t.Fatal(err)
		}
		if out.WebURL != wantWebURL {
			t.Errorf("web_url = %q, want %q", out.WebURL, wantWebURL)
		}
	})
	t.Run("search", func(t *testing.T) {
		_, out, err := handleSearch(c)(ctx, req, SearchInput{Pattern: "CV"})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Results) != 1 || out.Results[0].WebURL != wantWebURL {
			t.Errorf("results = %+v, want one with web_url %q", out.Results, wantWebURL)
		}
	})
	t.Run("download_file", func(t *testing.T) {
		_, out, err := handleDownloadFile(c)(ctx, req, DownloadFileInput{SpaceID: "s1", Path: "/CV.txt"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Content != "CV text" || out.WebURL != wantWebURL {
			t.Errorf("content = %q, web_url = %q; want %q and %q", out.Content, out.WebURL, "CV text", wantWebURL)
		}
	})
	t.Run("find_and_download", func(t *testing.T) {
		_, out, err := handleFindAndDownload(c)(ctx, req, FindAndDownloadInput{Pattern: "CV"})
		if err != nil {
			t.Fatal(err)
		}
		if out.WebURL != wantWebURL {
			t.Errorf("web_url = %q, want %q", out.WebURL, wantWebURL)
		}
	})
}

// A failed link lookup must not fail a download that already succeeded.
func TestDownloadFileWithoutWebURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PROPFIND" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	_, out, err := handleDownloadFile(c)(context.Background(), &mcp.CallToolRequest{},
		DownloadFileInput{SpaceID: "s1", Path: "/a.txt"})
	if err != nil {
		t.Fatalf("download failed because the link lookup failed: %v", err)
	}
	if out.Content != "hello" || out.WebURL != "" {
		t.Errorf("content = %q, web_url = %q", out.Content, out.WebURL)
	}
}

func TestServerInstructionsExplainWebURL(t *testing.T) {
	for _, want := range []string{"web_url", "signed in to oCIS", "never downloads", `"path"`} {
		if !strings.Contains(ServerInstructions, want) {
			t.Errorf("ServerInstructions lacks %q", want)
		}
	}
}

// A rate-limited link lookup must not hold back a finished download.
func TestDownloadFileLinkLookupIsBounded(t *testing.T) {
	old := webURLLookupTimeout
	webURLLookupTimeout = 100 * time.Millisecond
	defer func() { webURLLookupTimeout = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PROPFIND" {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	start := time.Now()
	_, out, err := handleDownloadFile(c)(context.Background(), &mcp.CallToolRequest{},
		DownloadFileInput{SpaceID: "s1", Path: "/a.txt"})
	if err != nil || out.Content != "hello" {
		t.Fatalf("download = %q, %v", out.Content, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("download took %v waiting for the optional link", d)
	}
}

// Search fields from the 200 propstat survive a later 404 propstat for unknown properties.
func TestSearchIgnoresNotFoundPropstats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response>
  <d:href>/dav/spaces/s1/a.txt</d:href>
  <d:propstat><d:prop><d:resourcetype/><oc:fileid>s1!a</oc:fileid>
    <oc:highlights>hit</oc:highlights><oc:score>0.5</oc:score><oc:spaceid>s1</oc:spaceid>
  </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
  <d:propstat><d:prop><oc:privatelink/></d:prop><d:status>HTTP/1.1 404 Not Found</d:status></d:propstat>
</d:response></d:multistatus>`))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	_, out, err := handleSearch(c)(context.Background(), &mcp.CallToolRequest{}, SearchInput{Pattern: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 {
		t.Fatalf("results = %+v", out.Results)
	}
	if r := out.Results[0]; r.Highlights != "hit" || r.Score != "0.5" || r.SpaceID != "s1" {
		t.Errorf("result = %+v, want highlights, score and space_id from the 200 propstat", r)
	}
}
