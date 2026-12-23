package slack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ErrNotAnEmail is returned by DownloadEmailHTML for an HTML answer that
// isn't Slack's email page (a sign-in page, an error page).
var ErrNotAnEmail = errors.New("slack: not an email page")

// emailPageMark is the <body> of Slack's email page.
const emailPageMark = `<body style="margin: 0; padding: 12px;">`

// DownloadEmailHTML fetches an email file's url_private?iframe=1, the
// document Slack's EmailIframe shows. Like DownloadCanvasHTML it takes an
// HTML answer only from a file URL (every redirect hop too, see
// checkRedirect) and only when it is that page. The body is read up to max
// bytes; it is never written to disk.
func (c *Client) DownloadEmailHTML(ctx context.Context, rawURL string, max int64) (string, error) {
	if c.SignedOut() {
		return "", ErrSignedOut
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", scrubErr(err)
	}
	q := u.Query()
	q.Set("iframe", "1")
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", scrubErr(err)
	}
	if !c.credsOK(req.URL) {
		return "", ErrUntrustedHost
	}
	if !FileURL(req.URL) {
		return "", ErrNotAFile
	}
	req.Header.Set("Cookie", c.cookieHeader())
	HonestHeaders(req.Header)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", scrubErr(err)
	}
	defer resp.Body.Close()
	if resp.Request != nil && !FileURL(resp.Request.URL) {
		return "", ErrNotAFile
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("slack: email page: http %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return "", scrubErr(err)
	}
	if int64(len(b)) > max {
		return "", errors.New("slack: email page too large")
	}
	if !strings.Contains(string(b), emailPageMark) {
		return "", ErrNotAnEmail
	}
	return string(b), nil
}
