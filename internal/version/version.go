package version

import (
	"net/http"
	"runtime"
)

var (
	Version = "dev"

	GitCommit = "unknown"

	BuildTime = "unknown"
)

// UserAgent identifies this build to servers it calls, as
// panda/<version> (<os>/<arch>).
func UserAgent() string {
	return "panda/" + Version + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")"
}

type Transport struct {
	Base http.RoundTripper
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := *req
	r.Header = req.Header.Clone()
	r.Header.Set("User-Agent", UserAgent())

	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}

	return base.RoundTrip(&r)
}
