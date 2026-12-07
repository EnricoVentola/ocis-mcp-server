package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const testAppList = `{"mime-types":[
 {"mime_type":"application/vnd.openxmlformats-officedocument.wordprocessingml.document","ext":"docx",
  "default_application":"OnlyOffice","app_providers":[{"name":"Collabora"},{"name":"OnlyOffice"}]},
 {"mime_type":"application/vnd.oasis.opendocument.text","ext":"odt",
  "app_providers":[{"name":"Collabora"},{"name":"OnlyOffice"}]},
 {"mime_type":"text/markdown","ext":"md","default_application":"Gone",
  "app_providers":[{"name":"OnlyOffice"}]},
 {"mime_type":"application/zip","ext":"zip","app_providers":[]}]}`

func appListServer(t *testing.T, status int, body string) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/list" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		calls.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(newTestConfig(srv.URL)), &calls
}

func TestAppFor(t *testing.T) {
	c, calls := appListServer(t, http.StatusOK, testAppList)
	tests := []struct {
		name, contentType, file, want string
	}{
		{"server default", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "CV.docx", "OnlyOffice"},
		{"MIME type with parameters", "application/vnd.openxmlformats-officedocument.wordprocessingml.document; charset=UTF-8", "CV.docx", "OnlyOffice"},
		{"no default: first app", "application/vnd.oasis.opendocument.text", "a.odt", "Collabora"},
		{"default not among the apps: first app", "text/markdown", "a.md", "OnlyOffice"},
		{"unknown MIME type: by extension", "application/octet-stream", "Report.DOCX", "OnlyOffice"},
		{"type without apps", "application/zip", "a.zip", ""},
		{"unknown type", "image/png", "a.png", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.AppFor(context.Background(), tt.contentType, tt.file); got != tt.want {
				t.Errorf("AppFor(%q, %q) = %q, want %q", tt.contentType, tt.file, got, tt.want)
			}
		})
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("app list fetched %d times, want once (cached)", n)
	}
}

func TestAppForWithoutAppList(t *testing.T) {
	c, calls := appListServer(t, http.StatusNotFound, `{}`)
	for range 3 {
		if got := c.AppFor(context.Background(), "application/vnd.oasis.opendocument.text", "a.odt"); got != "" {
			t.Errorf("AppFor = %q, want none", got)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("app list fetched %d times, want once (failure remembered)", n)
	}
}

func TestAppURL(t *testing.T) {
	c := New(newTestConfig("http://ocis.internal:9200"))
	tests := []struct {
		name, fileID, app, webURL, want string
	}{
		{
			name:   "public URL from the private link",
			fileID: "storage$space!node", app: "OnlyOffice",
			webURL: "https://cloud.example.com/f/storage$space%21node",
			want:   "https://cloud.example.com/external?app=OnlyOffice&contextRouteName=files-spaces-personal&fileId=storage%24space%21node",
		},
		{
			name:   "oCIS under a path prefix",
			fileID: "id", app: "Collabora",
			webURL: "https://example.com/cloud/f/id",
			want:   "https://example.com/cloud/external?app=Collabora&contextRouteName=files-spaces-personal&fileId=id",
		},
		{
			name:   "no private link: configured oCIS URL",
			fileID: "id", app: "OnlyOffice",
			want: "http://ocis.internal:9200/external?app=OnlyOffice&contextRouteName=files-spaces-personal&fileId=id",
		},
		{name: "no app", fileID: "id", app: "", want: ""},
		{name: "no file ID", fileID: "", app: "OnlyOffice", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.AppURL(tt.fileID, tt.app, tt.webURL); got != tt.want {
				t.Errorf("AppURL = %q\n want %q", got, tt.want)
			}
		})
	}
}
