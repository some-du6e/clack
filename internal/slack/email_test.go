package slack

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The email page is read from a file URL with ?iframe=1, and no other HTML
// answer passes for it.
func TestDownloadEmailHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch {
		case r.URL.Path == "/files-pri/T1-F1/email" && r.URL.Query().Get("iframe") == "1":
			_, _ = io.WriteString(w, `<html>`+emailPageMark+`Acme News</body></html>`)
		default:
			_, _ = io.WriteString(w, `<html><body>Sign in</body></html>`)
		}
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-test", Cookie: "xoxd-test", TeamURL: srv.URL + "/"})
	ctx := context.Background()
	got, err := c.DownloadEmailHTML(ctx, srv.URL+"/files-pri/T1-F1/email", 1<<20)
	if err != nil || !strings.Contains(got, "Acme News") {
		t.Fatalf("page %q, %v", got, err)
	}
	if _, err := c.DownloadEmailHTML(ctx, srv.URL+"/files-pri/T1-F2/email", 1<<20); !errors.Is(err, ErrNotAnEmail) {
		t.Errorf("a sign-in page: %v", err)
	}
	if _, err := c.DownloadEmailHTML(ctx, srv.URL+"/ssb/redirect", 1<<20); !errors.Is(err, ErrNotAFile) {
		t.Errorf("a non-file URL: %v", err)
	}
}
