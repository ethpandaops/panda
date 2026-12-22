package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
)

func TestFaucetProxyRewrite(t *testing.T) {
	h := NewFaucetHandler(logrus.New(), FaucetConfig{Username: "user", Password: "pass"})
	const host = "faucet-agents.net-1.ethpandaops.io"
	checkCredentialRelay(t, h, h.getOrCreateProxy(host), "/faucet/net-1", host)
}

func TestFaucetServeHTTPValidation(t *testing.T) {
	h := NewFaucetHandler(logrus.New(), FaucetConfig{})

	for _, path := range []string{"/nope", "/faucet/", "/faucet/BAD_NET/api/x"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code, "path %q should be rejected", path)
	}
}
