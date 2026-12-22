// Package sshtest runs a fake SSH CA and a jump host with hosts behind it, for
// tests of the packages that log in through them.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/sshaccess"
)

// CA is a fake step-ca. Change how it answers through Set and SetValidAfter.
type CA struct {
	*httptest.Server

	Key ssh.PublicKey

	mu         sync.Mutex
	requests   []sshaccess.SignRequest
	validFor   time.Duration
	validAfter time.Duration
	status     int
	principal  string
}

// NewCA starts a CA that signs whatever it is asked to.
func NewCA(t testing.TB) *CA {
	t.Helper()

	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	signer, err := ssh.NewSignerFromKey(caKey)
	require.NoError(t, err)

	f := &CA{Key: signer.PublicKey(), validFor: 5 * time.Minute, validAfter: -time.Minute}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/1.0/ssh/sign" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)

			return
		}

		var req sshaccess.SignRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decoding sign request: %v", err)
		}

		f.mu.Lock()
		f.requests = append(f.requests, req)
		validFor, validAfter, status, principal := f.validFor, f.validAfter, f.status, f.principal
		f.mu.Unlock()

		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"status":` + strconv.Itoa(status) + `,"message":"refused by the test CA"}`))

			return
		}

		key, err := ssh.ParsePublicKey(req.PublicKey)
		if err != nil {
			t.Errorf("sign request public key: %v", err)
			w.WriteHeader(http.StatusBadRequest)

			return
		}

		principals := req.Principals
		if principal != "" {
			principals = []string{principal}
		}

		now := time.Now()
		cert := &ssh.Certificate{
			Key:             key,
			CertType:        ssh.UserCert,
			KeyId:           "test",
			ValidPrincipals: principals,
			ValidAfter:      uint64(now.Add(validAfter).Unix()),
			ValidBefore:     uint64(now.Add(validFor).Unix()),
		}
		if err := cert.SignCert(rand.Reader, signer); err != nil {
			t.Errorf("signing: %v", err)
		}

		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"crt": base64.StdEncoding.EncodeToString(cert.Marshal())})
	}))
	t.Cleanup(f.Close)

	return f
}

// Set makes the CA sign certificates that last validFor, answer with status
// unless it is 0, and sign for principal instead of the requested one unless it
// is empty.
func (f *CA) Set(validFor time.Duration, status int, principal string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.validFor, f.status, f.principal = validFor, status, principal
}

// SetValidAfter makes certificates valid from offset after they are signed.
func (f *CA) SetValidAfter(offset time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.validAfter = offset
}

// Signed returns the requests the CA has received.
func (f *CA) Signed() []sshaccess.SignRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]sshaccess.SignRequest(nil), f.requests...)
}
