package version

import "net/http"

var (
	Version = "dev"

	GitCommit = "unknown"

	BuildTime = "unknown"
)

func UserAgent() string {
	return userAgent
}

var userAgent = "panda/" + Version

type Transport struct {
	Base http.RoundTripper
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := *req
	r.Header = req.Header.Clone()
	r.Header.Set("User-Agent", userAgent)

	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}

	return base.RoundTrip(&r)
}
