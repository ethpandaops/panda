// Package sshaccess logs in to hosts with short-lived certificates from an SSH
// CA, through a jump host.
package sshaccess

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

const signTimeout = 30 * time.Second

// ErrRefused means the CA's policy refused the certificate.
var ErrRefused = errors.New("refused")

// SignRequest is the body of step-ca's POST /1.0/ssh/sign.
type SignRequest struct {
	PublicKey   []byte   `json:"publicKey"`
	OTT         string   `json:"ott"`
	CertType    string   `json:"certType"`
	Principals  []string `json:"principals"`
	ValidBefore string   `json:"validBefore,omitempty"`
}

// Sign asks the step-ca SSH CA at caURL for a user certificate whose only
// principal is principal, and checks that it signed exactly that for key.
func Sign(ctx context.Context, caURL, token string, key ssh.PublicKey, principal, lifetime string) (*ssh.Certificate, error) {
	body, err := json.Marshal(SignRequest{
		PublicKey:   key.Marshal(),
		OTT:         token,
		CertType:    "user",
		Principals:  []string{principal},
		ValidBefore: lifetime,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, signTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(caURL, "/")+"/1.0/ssh/sign", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := caClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking the SSH CA at %s: %w", caURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("the SSH CA at %s rejected the token: %s", caURL, caMessage(data))
	case http.StatusForbidden:
		requested := "a certificate for " + principal
		if lifetime != "" {
			requested += " valid for " + lifetime
		}

		return nil, fmt.Errorf("the SSH CA at %s %w %s: %s", caURL, ErrRefused, requested, caMessage(data))
	default:
		return nil, fmt.Errorf("the SSH CA at %s returned status %d: %s", caURL, resp.StatusCode, caMessage(data))
	}

	var signed struct {
		Certificate string `json:"crt"`
	}

	if err := json.Unmarshal(data, &signed); err != nil {
		return nil, fmt.Errorf("reading the SSH CA's response: %w", err)
	}

	raw, err := base64.StdEncoding.DecodeString(signed.Certificate)
	if err != nil {
		return nil, fmt.Errorf("reading the SSH CA's certificate: %w", err)
	}

	parsed, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("reading the SSH CA's certificate: %w", err)
	}

	cert, ok := parsed.(*ssh.Certificate)
	if !ok || cert.CertType != ssh.UserCert || !bytes.Equal(cert.Key.Marshal(), key.Marshal()) ||
		!slices.Equal(cert.ValidPrincipals, []string{principal}) {
		return nil, fmt.Errorf("the SSH CA at %s returned something other than a user certificate for this key and %s", caURL, principal)
	}

	return cert, nil
}

var caClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func caMessage(body []byte) string {
	var parsed struct {
		Message string `json:"message"`
	}

	if json.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
		return printable(parsed.Message)
	}

	return printable(strings.TrimSpace(string(body)))
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}

		return r
	}, s)
}
