package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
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

var (
	faucetNetworkPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$|^[a-z0-9]$`)
	faucetAddressPattern = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	faucetAmountPattern  = regexp.MustCompile(`^[0-9]+$`)
)

func (s *service) evmBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.EVMFaucet, s.handleEVMFaucet),
		operations.Bind(operations.EVMFaucetStart, s.faucetStart),
		operations.Bind(operations.EVMFaucetStatus, s.faucetStatus),
	}
}

func (s *service) handleEVMFaucet(w http.ResponseWriter, r *http.Request) {
	network, address, amountWei, ok := s.decodeFaucetRequest(w, r)
	if !ok {
		return
	}

	job, status, err := s.faucetJobStore().start(r.Context(), network, address, amountWei, "")
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 600*time.Second)
	defer cancel()
	for {
		if job.State == operations.FaucetJobFailed {
			writeAPIError(w, http.StatusBadGateway, "faucet job "+job.ID+" failed: "+job.Error)
			return
		}
		if job.ClaimHash != "" {
			result := &faucet.Result{Session: job.Session, Target: job.Address, ClaimHash: job.ClaimHash, AmountWei: job.AmountWei, Confirmed: job.State == operations.FaucetJobConfirmed, BlockNumber: job.BlockNumber}
			writeOperationResponse(s.log, w, http.StatusOK, operations.Response{Kind: operations.ResultKindObject, Data: result, Meta: map[string]any{"job_id": job.ID}})
			return
		}
		if job.Terminal {
			writeAPIError(w, http.StatusBadGateway, "faucet job "+job.ID+" stopped: "+job.Error+"; check original address balance before retrying")
			return
		}
		select {
		case <-ctx.Done():
			writeAPIError(w, http.StatusGatewayTimeout, "faucet wait ended; job "+job.ID+" continues independently; poll evm.faucet_status")
			return
		case <-time.After(faucetReceiptPollInterval):
		}
		job, _ = s.faucetJobStore().get(job.ID, requestOwner(r.Context()))
	}
}

func (s *service) decodeFaucetRequest(w http.ResponseWriter, r *http.Request) (string, string, *big.Int, bool) {
	if !s.faucetAuthenticated(r.Context()) {
		writeAPIError(w, http.StatusUnauthorized,
			"panda auth required to use the faucet: run 'panda auth login' first")

		return "", "", nil, false
	}

	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return "", "", nil, false
	}

	network, err := requiredStringArg(req.Args, "network")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return "", "", nil, false
	}

	if !faucetNetworkPattern.MatchString(network) {
		writeAPIError(w, http.StatusBadRequest, "invalid network name")

		return "", "", nil, false
	}

	address, err := requiredStringArg(req.Args, "address")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return "", "", nil, false
	}
	if !faucetAddressPattern.MatchString(address) {
		writeAPIError(w, http.StatusBadRequest, "invalid Ethereum address")
		return "", "", nil, false
	}
	var amountWei *big.Int
	if raw, ok := req.Args["amount_wei"]; ok && raw != nil {
		value, valid := raw.(string)
		if !valid || !faucetAmountPattern.MatchString(value) {
			writeAPIError(w, http.StatusBadRequest, "amount_wei must be a decimal wei string")
			return "", "", nil, false
		}
		amountWei, valid = new(big.Int).SetString(value, 10)
		if !valid || amountWei.Sign() <= 0 {
			writeAPIError(w, http.StatusBadRequest, "amount_wei must be a positive decimal wei string")
			return "", "", nil, false
		}
	}

	if err := s.faucetNetworkKnown(network); err != nil {
		writeOperationResult(w, operations.Media{}, err)

		return "", "", nil, false
	}

	return network, address, amountWei, true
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
