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

// File names with '#', '?', '%' and spaces must reach oCIS as names: before, '#' started a
// URL fragment, '?' a query, and '%' an escape sequence.
func TestPathToolsSendSpecialNamesIntact(t *testing.T) {
	const space = "s1"
	names := []string{"Invoice #42.pdf", "What?.txt", "50% off.txt", "plain name.txt"}

	var gotPath, gotQuery, gotDestination, gotGet string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotDestination = r.URL.Path, r.URL.RawQuery, r.Header.Get("Destination")
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"></d:multistatus>`))
		case http.MethodGet:
			gotGet = r.URL.Path + "?" + r.URL.RawQuery
			_, _ = w.Write([]byte("content"))
		default:
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	ctx, req := context.Background(), &mcp.CallToolRequest{}

	for _, name := range names {
		want := "/dav/spaces/" + space + "/Folder/" + name
		t.Run(name, func(t *testing.T) {
			if _, out, err := handleDownloadFile(c)(ctx, req, DownloadFileInput{SpaceID: space, Path: "/Folder/" + name}); err != nil || out.Content != "content" {
				t.Fatalf("download: %q, %v", out.Content, err)
			}
			if gotGet != want+"?" {
				t.Errorf("GET %q, want path %q and no query", gotGet, want)
			}

			if _, _, err := handleGetFileInfo(c)(ctx, req, GetFileInfoInput{SpaceID: space, Path: "/Folder/" + name}); err == nil {
				t.Errorf("get_file_info on an empty multistatus should fail")
			}
			if gotPath != want || gotQuery != "" {
				t.Errorf("PROPFIND path %q query %q, want %q", gotPath, gotQuery, want)
			}

			if _, _, err := handleMoveFile(c)(ctx, req, MoveFileInput{SpaceID: space, SourcePath: "/Folder/" + name, DestPath: "/Archive/" + name}); err != nil {
				t.Fatalf("move: %v", err)
			}
			if gotPath != want {
				t.Errorf("MOVE path %q, want %q", gotPath, want)
			}
			if !strings.HasPrefix(gotDestination, srv.URL+"/dav/spaces/") || strings.ContainsAny(strings.TrimPrefix(gotDestination, srv.URL), "#? ") {
				t.Errorf("Destination %q is not an escaped URL", gotDestination)
			}
		})
	}
}

const folderThenFile = `<?xml version="1.0" encoding="UTF-8"?>
<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">
  <d:response><d:href>/dav/spaces/s1/Projects/</d:href><d:propstat><d:prop>
    <d:resourcetype><d:collection/></d:resourcetype><oc:name>Projects</oc:name>
  </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
  <d:response><d:href>/dav/spaces/s1/Docs/Projects%20%2342.txt</d:href><d:propstat><d:prop>
    <d:resourcetype/><d:getcontenttype>text/plain</d:getcontenttype><oc:name>Projects #42.txt</oc:name>
  </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`

func TestFindAndDownloadSkipsFolders(t *testing.T) {
	var getPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "REPORT" {
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(folderThenFile))
			return
		}
		getPath = r.URL.Path
		_, _ = w.Write([]byte("project notes"))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	_, out, err := handleFindAndDownload(c)(context.Background(), &mcp.CallToolRequest{}, FindAndDownloadInput{Pattern: "Projects"})
	if err != nil {
		t.Fatal(err)
	}
	if out.FileName != "Projects #42.txt" || out.Content != "project notes" {
		t.Errorf("got %q with %q, want the file, not the folder", out.FileName, out.Content)
	}
	// The href from oCIS is already escaped and must not be escaped again.
	if getPath != "/dav/spaces/s1/Docs/Projects #42.txt" {
		t.Errorf("downloaded %q", getPath)
	}
}

func TestFindAndDownloadOnlyFolders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "REPORT" {
			t.Errorf("unexpected %s %s: folders must not be downloaded", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(strings.Replace(folderThenFile, "<d:resourcetype/>", "<d:resourcetype><d:collection/></d:resourcetype>", 1)))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	_, _, err := handleFindAndDownload(c)(context.Background(), &mcp.CallToolRequest{}, FindAndDownloadInput{Pattern: "Projects"})
	if err == nil || !strings.Contains(err.Error(), "only folders") {
		t.Errorf("err = %v, want a clear only-folders error", err)
	}
}
