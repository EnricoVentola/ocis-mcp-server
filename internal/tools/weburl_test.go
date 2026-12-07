package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

// The app link uses oCIS's public URL from the private link, not the test server's URL.
const wantAppURL = "https://cloud.example.com/external?app=OnlyOffice&contextRouteName=files-spaces-personal&fileId=s1%21cv"

// appList offers two apps for text/plain, with OnlyOffice as the server's default.
const appList = `{"mime-types":[
 {"mime_type":"image/png","ext":"png","app_providers":[]},
 {"mime_type":"text/plain","ext":"txt","default_application":"OnlyOffice",
  "app_providers":[{"name":"Collabora"},{"name":"OnlyOffice"}]}]}`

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
			if r.URL.Path == "/app/list" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(appList))
				return
			}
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
		if out.WebURL != wantWebURL || out.AppURL != wantAppURL || out.AppName != "OnlyOffice" {
			t.Errorf("links = %q, %q, %q; want %q, %q, OnlyOffice", out.WebURL, out.AppURL, out.AppName, wantWebURL, wantAppURL)
		}
	})
	t.Run("search", func(t *testing.T) {
		_, out, err := handleSearch(c)(ctx, req, SearchInput{Pattern: "CV"})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Results) != 1 || out.Results[0].WebURL != wantWebURL || out.Results[0].AppURL != wantAppURL {
			t.Errorf("results = %+v, want one with web_url %q and app_url %q", out.Results, wantWebURL, wantAppURL)
		}
	})
	t.Run("download_file", func(t *testing.T) {
		_, out, err := handleDownloadFile(c)(ctx, req, DownloadFileInput{SpaceID: "s1", Path: "/CV.txt"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Content != "CV text" || out.WebURL != wantWebURL || out.AppURL != wantAppURL {
			t.Errorf("content = %q, web_url = %q, app_url = %q", out.Content, out.WebURL, out.AppURL)
		}
	})
	t.Run("find_and_download", func(t *testing.T) {
		_, out, err := handleFindAndDownload(c)(ctx, req, FindAndDownloadInput{Pattern: "CV"})
		if err != nil {
			t.Fatal(err)
		}
		if out.WebURL != wantWebURL || out.AppURL != wantAppURL || out.AppName != "OnlyOffice" {
			t.Errorf("links = %q, %q, %q", out.WebURL, out.AppURL, out.AppName)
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
	for _, want := range []string{"app_url", "app_name", "web_url", "signed in to oCIS", "downloads a file by itself", `"path"`} {
		if !strings.Contains(ServerInstructions, want) {
			t.Errorf("ServerInstructions lacks %q", want)
		}
	}
}

// Folders get a web_url but never an app link.
func TestListFilesAppLinksOnlyForFiles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/list" {
			_, _ = w.Write([]byte(appList))
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">
  <d:response><d:href>/dav/spaces/s1/</d:href><d:propstat><d:prop>
    <d:resourcetype><d:collection/></d:resourcetype><oc:fileid>s1!root</oc:fileid>
  </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/dav/spaces/s1/notes.txt</d:href><d:propstat><d:prop>
    <d:resourcetype/><d:getcontenttype>text/plain</d:getcontenttype><oc:fileid>s1!notes</oc:fileid>
  </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/dav/spaces/s1/sub/</d:href><d:propstat><d:prop>
    <d:resourcetype><d:collection/></d:resourcetype><oc:fileid>s1!sub</oc:fileid>
  </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	_, out, err := handleListFiles(c)(context.Background(), &mcp.CallToolRequest{}, ListFilesInput{SpaceID: "s1", Path: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 2 {
		t.Fatalf("files = %+v, want notes.txt and sub", out.Files)
	}
	for _, f := range out.Files {
		if f.WebURL == "" {
			t.Errorf("%s has no web_url", f.Name)
		}
		if gotApp := f.AppURL != ""; gotApp != (f.Type == "file") {
			t.Errorf("%s (%s): app_url = %q", f.Name, f.Type, f.AppURL)
		}
	}
}
