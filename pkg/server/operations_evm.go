package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/faucet"
	"github.com/ethpandaops/panda/pkg/operations"
)

const faucetClaimTimeout = 12 * time.Minute

const (
	faucetReceiptTimeout      = 30 * time.Second
	faucetReceiptPollInterval = 2 * time.Second
)

const faucetReceiptInstance = "lb"

func (s *service) evmBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.EVMFaucetStart, s.faucetStart),
		operations.Bind(operations.EVMFaucetStatus, s.faucetStatus),
	}
}

func (s *service) faucetNetworkKnown(network string) error {
	if s.cartographoorClient == nil {
		return nil
	}

	if _, ok := s.cartographoorClient.GetNetwork(network); !ok {
		return operations.NewError(http.StatusNotFound, "network not found: "+network+". Use network.list for current ids.")
	}

	return nil
}

func (s *service) faucetAuthenticated(ctx context.Context) bool {
	auth, ok := authorityFrom(ctx)

	switch {
	case !ok:
		return false
	case auth.proxy.ownCredentials:
		return s.credentials != nil && s.credentials.Status().Authenticated
	default:
		return auth.kind == principalConnection
	}
}

func (s *service) awaitFaucetReceipt(ctx context.Context, network string, result *faucet.Result) error {
	ctx, cancel := context.WithTimeout(ctx, faucetReceiptTimeout)
	defer cancel()

	var lastErr error

	for {
		raw, _, err := s.ethNodeExecutionRPC(
			ctx, network, faucetReceiptInstance,
			"eth_getTransactionReceipt", []any{result.ClaimHash},
		)
		if err != nil {
			lastErr = err
		} else if receipt, ok := raw.(map[string]any); ok {
			return applyFaucetReceipt(result, receipt)
		}

		select {
		case <-ctx.Done():
			s.log.WithError(lastErr).WithFields(logrus.Fields{
				"network":    network,
				"claim_hash": result.ClaimHash,
			}).Warn("Faucet claim submitted but not seen on-chain within the receipt wait")

			return nil
		case <-time.After(faucetReceiptPollInterval):
		}
	}
}

func applyFaucetReceipt(result *faucet.Result, receipt map[string]any) error {
	if status, ok := receipt["status"].(string); ok && status != "0x1" {
		return fmt.Errorf("claim transaction %s reverted on-chain (status %s)", result.ClaimHash, status)
	}

	blockHex, ok := receipt["blockNumber"].(string)
	if !ok {
		return fmt.Errorf("claim transaction %s receipt has no block number", result.ClaimHash)
	}

	block, err := parseHexUint64(blockHex)
	if err != nil {
		return fmt.Errorf("claim transaction %s has an unparseable block number %q: %w",
			result.ClaimHash, blockHex, err)
	}

	result.Confirmed = true
	result.BlockNumber = block

	return nil
}

type proxyFaucetTransport struct {
	s       *service
	network string
}

func (p *proxyFaucetTransport) Do(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	headers := http.Header{}
	if body != nil {
		headers.Set("Content-Type", "application/json")
	}

	data, status, _, err := p.s.proxyRequest(ctx, method, "/faucet/"+p.network+path, reader, headers)

	return data, status, err
}
