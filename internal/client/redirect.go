package client

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/config"
)

// NoRedirect is the CheckRedirect of every http.Client that sends the API key: a
// redirect is handed out instead of followed. The next address would get the key
// and, after a 307 or 308, the whole order. After the other codes the POST becomes
// a GET, and the page it returns looks like an answer to the order.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// isRedirect reports whether a status sends the request to another address.
func isRedirect(status int) bool {
	return status >= http.StatusMultipleChoices && status < http.StatusBadRequest
}

// Redirected is the error for a reply that sends the request to another address. It
// names both addresses without the query, which holds the key of a GET.
func Redirected(resp *http.Response) *APIError {
	asked := resp.Request.URL
	next, err := resp.Location()
	if err != nil {
		return &APIError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("%s answered with a redirect that names no address", plainURL(asked)),
			hint:       "Check that the host is the address of the OpenAlgo server: `openalgo doctor` shows it.",
		}
	}
	e := &APIError{
		StatusCode: resp.StatusCode,
		Message:    fmt.Sprintf("%s redirects to %s, and the API key was not sent there", plainURL(asked), plainURL(next)),
		hint:       "Something in front of OpenAlgo can do this, such as a login page or a proxy, and so can an error inside OpenAlgo. Set the new address as the host only if it is your OpenAlgo server.",
	}
	if asked.Scheme == "http" && next.Scheme == "https" && strings.EqualFold(asked.Hostname(), next.Hostname()) {
		host := *next
		// Behind a proxy OpenAlgo can live below a path, which belongs to the host.
		host.Path, _, _ = strings.Cut(next.Path, config.APIPrefix)
		if host.Path == next.Path {
			host.Path = ""
		}
		address := plainURL(&host)
		e.hint = fmt.Sprintf("This server wants https. Set its host to %s: run `openalgo profile login --host %s`, with --name when the profile is not the one named default, or change OPENALGO_HOST.", address, address)
	}
	return e
}

// plainURL is a URL without its query and without a user name and password.
func plainURL(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}
