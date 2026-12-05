package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/owncloud/ocis-mcp-server/internal/client"
)

const docxMIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

func testDOCX(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestHandleDownloadFileExtractsDOCX(t *testing.T) {
	doc := testDOCX(t, "Ten years of platform engineering")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", docxMIME+"; charset=UTF-8")
		_, _ = w.Write(doc)
	}))
	defer srv.Close()

	c := client.New(newTestConfig(srv.URL))
	_, out, err := handleDownloadFile(c)(context.Background(), &mcp.CallToolRequest{}, DownloadFileInput{
		SpaceID: "s1", Path: "/Documents/CV.docx",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.ExtractedFrom != "docx" {
		t.Errorf("ExtractedFrom = %q, want docx", out.ExtractedFrom)
	}
	if !strings.Contains(out.Content, "Ten years of platform engineering") {
		t.Errorf("Content = %q", out.Content)
	}
	if out.Size != len(doc) {
		t.Errorf("Size = %d, want %d", out.Size, len(doc))
	}
}

func TestRenderContent(t *testing.T) {
	t.Run("docx detected by extension when type is generic", func(t *testing.T) {
		r := renderContent(testDOCX(t, "hello"), "application/octet-stream", "a.docx", false)
		if r.extractedFrom != "docx" || !strings.Contains(r.content, "hello") {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("corrupt document reports the problem", func(t *testing.T) {
		r := renderContent([]byte("garbage"), docxMIME, "a.docx", false)
		if r.extractedFrom != "" || !strings.Contains(r.content, "could not be extracted") {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("oversized document is not parsed", func(t *testing.T) {
		r := renderContent([]byte("partial"), docxMIME, "a.docx", true)
		if !strings.Contains(r.content, "too large") {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("other binary files are described", func(t *testing.T) {
		r := renderContent([]byte{0xff, 0xd8}, "image/jpeg", "a.jpg", false)
		if !strings.HasPrefix(r.content, "[Binary file, 2 bytes, type: image/jpeg]") {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("long text is truncated", func(t *testing.T) {
		r := renderContent([]byte(strings.Repeat("a", maxTextBytes+10)), "text/plain", "a.txt", false)
		if !r.truncated || len(r.content) != maxTextBytes {
			t.Errorf("truncated=%v len=%d", r.truncated, len(r.content))
		}
	})
}

// oCIS ignores the REPORT path when searching, so a space filter must be sent as a KQL
// scope term in the pattern itself.
func TestSearchSpaceScope(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(207)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"></d:multistatus>`))
	}))
	defer srv.Close()
	c := client.New(newTestConfig(srv.URL))
	space := "storage$space-1"

	if _, _, err := handleSearch(c)(context.Background(), &mcp.CallToolRequest{}, SearchInput{Pattern: "cv", SpaceID: space}); err != nil {
		t.Fatal(err)
	}
	if want := "<oc:pattern>*cv* scope:storage$space-1</oc:pattern>"; !strings.Contains(gotBody, want) {
		t.Errorf("search body missing %q:\n%s", want, gotBody)
	}

	if _, _, err := handleSearchByTag(c)(context.Background(), &mcp.CallToolRequest{}, SearchByTagInput{Tag: "x", SpaceID: space}); err != nil {
		t.Fatal(err)
	}
	if want := "<oc:pattern>Tags:x scope:storage$space-1</oc:pattern>"; !strings.Contains(gotBody, want) {
		t.Errorf("tag search body missing %q:\n%s", want, gotBody)
	}

	_, _, _ = handleFindAndDownload(c)(context.Background(), &mcp.CallToolRequest{}, FindAndDownloadInput{Pattern: "cv", SpaceID: space})
	if want := "<oc:pattern>*cv* scope:storage$space-1</oc:pattern>"; !strings.Contains(gotBody, want) {
		t.Errorf("find_and_download body missing %q:\n%s", want, gotBody)
	}

	if _, _, err := handleSearch(c)(context.Background(), &mcp.CallToolRequest{}, SearchInput{Pattern: "cv"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotBody, "scope:") {
		t.Errorf("unscoped search must not add a scope term:\n%s", gotBody)
	}
}
