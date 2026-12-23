package slack

import (
	"errors"
	"net/http"
)

// Unreachable reports whether err is a call Slack never answered (the
// connection failing, timing out or being cut) or a gateway's answer that
// it couldn't reach Slack (502, 503, 504): worth asking again once the
// network is back. An answer from Slack, or a request Clack refused to
// send, isn't.
func Unreachable(err error) bool {
	if err == nil || refusal(err) {
		return false
	}
	var te *transportError
	if errors.As(err, &te) {
		return true
	}
	var he *HTTPError
	if errors.As(err, &he) {
		switch he.Status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	return false
}
