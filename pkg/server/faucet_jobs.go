package server

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ethpandaops/panda/pkg/faucet"
	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	faucetJobRetention    = time.Hour
	faucetMaxActiveJobs   = 8
	faucetMaxRetainedJobs = 256
)

type faucetJobEntry struct {
	operations.FaucetJob
	owner           string
	requestKeys     []string
	requestedAmount string
	addressKey      string
	finishedAt      time.Time
	cancel          context.CancelFunc
}

type faucetJobRunner func(context.Context, string, string, *big.Int, func(faucet.Progress)) error

type faucetJobs struct {
	mu       sync.Mutex
	jobs     map[string]*faucetJobEntry
	requests map[string]string
	active   map[string]string
	closed   bool
	run      faucetJobRunner
}

func newFaucetJobs(run faucetJobRunner) *faucetJobs {
	return &faucetJobs{jobs: make(map[string]*faucetJobEntry), requests: make(map[string]string), active: make(map[string]string), run: run}
}

func (s *service) faucetJobStore() *faucetJobs {
	s.faucetJobsOnce.Do(func() { s.faucetJobsInst = newFaucetJobs(s.runFaucetJob) })
	return s.faucetJobsInst
}

func (s *service) faucetStart(ctx context.Context, args operations.EVMFaucetStartArgs) (operations.FaucetJob, error) {
	if !faucetCredentialsReady(ctx) {
		return operations.FaucetJob{}, operations.NewError(http.StatusUnauthorized, "panda auth required to use the faucet: run 'panda auth login' first")
	}

	if len(args.RequestID) > 128 {
		return operations.FaucetJob{}, operations.NewError(http.StatusBadRequest, "request_id must be a nonempty string of at most 128 bytes")
	}

	if err := s.faucetNetworkKnown(args.Network); err != nil {
		return operations.FaucetJob{}, err
	}

	var amount *big.Int
	if args.AmountWei != "" {
		amount, _ = new(big.Int).SetString(args.AmountWei, 10)
	}

	job, status, err := s.faucetJobStore().start(ctx, args.Network, args.Address, amount, args.RequestID)
	if err != nil {
		return operations.FaucetJob{}, operations.NewError(status, err.Error())
	}

	return job, nil
}

func (s *service) faucetStatus(ctx context.Context, args operations.EVMFaucetStatusArgs) (operations.FaucetJob, error) {
	if !faucetCredentialsReady(ctx) {
		return operations.FaucetJob{}, operations.NewError(http.StatusUnauthorized, "panda auth required: run 'panda auth login' first")
	}

	job, ok := s.faucetJobStore().get(args.JobID, requestOwner(ctx))
	if !ok {
		return operations.FaucetJob{}, operations.NewError(http.StatusNotFound, "faucet job unavailable or expired; check the original address balance and receipt before retrying (jobs do not survive server restart)")
	}

	if job.Terminal && job.State == operations.FaucetJobSubmitted {
		job = s.recoverFaucetJob(ctx, job)
	}

	return job, nil
}

func (s *service) recoverFaucetJob(ctx context.Context, job operations.FaucetJob) operations.FaucetJob {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	result := &faucet.Result{Session: job.Session, Target: job.Address, ClaimHash: job.ClaimHash, AmountWei: job.AmountWei}

	var recoveryErr error
	if result.ClaimHash == "" && result.Session != "" {
		result, recoveryErr = faucet.NewWithTransport(&proxyFaucetTransport{s: s, network: job.Network}).PollClaim(ctx, job.Session, job.Address)
	}

	switch {
	case result != nil && result.ClaimHash != "" && recoveryErr == nil:
		raw, _, err := s.ethNodeExecutionRPC(ctx, job.Network, faucetReceiptInstance, "eth_getTransactionReceipt", []any{result.ClaimHash})
		if err == nil {
			if receipt, ok := raw.(map[string]any); ok {
				recoveryErr = applyFaucetReceipt(result, receipt)
			}
		}

		return s.faucetJobStore().recover(job.ID, result, recoveryErr)
	case errors.Is(recoveryErr, faucet.ErrClaimRejected):
		return s.faucetJobStore().recover(job.ID, nil, recoveryErr)
	default:
		return job
	}
}

func (j *faucetJobs) prune(now time.Time) {
	for id, entry := range j.jobs {
		if entry.Terminal && now.Sub(entry.finishedAt) >= faucetJobRetention {
			for _, key := range entry.requestKeys {
				delete(j.requests, key)
			}
			delete(j.jobs, id)
		}
	}
}

func (j *faucetJobs) start(parent context.Context, network, address string, amount *big.Int, requestID string) (operations.FaucetJob, int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return operations.FaucetJob{}, http.StatusServiceUnavailable, errors.New("server is stopping")
	}
	j.prune(time.Now())
	amountString := ""
	if amount != nil {
		amountString = amount.String()
		amount = new(big.Int).Set(amount)
	}
	owner := requestOwner(parent)
	addressKey := owner + "|" + network + ":" + strings.ToLower(address)
	requestKey := addressKey + ":default:" + amountString
	if requestID != "" {
		requestKey = addressKey + ":request:" + requestID
	}
	if id := j.requests[requestKey]; id != "" {
		entry := j.jobs[id]
		if entry.requestedAmount != amountString {
			return operations.FaucetJob{}, http.StatusConflict, errors.New("request_id already used with a different amount")
		}
		return entry.FaucetJob, http.StatusOK, nil
	}
	if id := j.active[addressKey]; id != "" {
		entry := j.jobs[id]
		if entry.requestedAmount != amountString {
			return operations.FaucetJob{}, http.StatusConflict, errors.New("address already has an active claim for a different amount")
		}
		if len(j.requests) >= 1024 {
			return operations.FaucetJob{}, http.StatusTooManyRequests, errors.New("local faucet recovery key capacity reached")
		}
		j.requests[requestKey] = id
		entry.requestKeys = append(entry.requestKeys, requestKey)
		return entry.FaucetJob, http.StatusOK, nil
	}
	if len(j.active) >= faucetMaxActiveJobs || len(j.jobs) >= faucetMaxRetainedJobs || len(j.requests) >= 1024 {
		return operations.FaucetJob{}, http.StatusTooManyRequests, errors.New("local faucet job capacity reached; poll existing jobs or retry later")
	}
	started := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), faucetClaimTimeout)
	entry := &faucetJobEntry{FaucetJob: operations.FaucetJob{
		ID: uuid.NewString(), Network: network, Address: address, AmountWei: amountString,
		State: operations.FaucetJobMining, StartedAt: started, ExpiresAt: started.Add(faucetClaimTimeout),
	}, owner: owner, requestKeys: []string{requestKey}, requestedAmount: amountString, addressKey: addressKey, cancel: cancel}
	j.jobs[entry.ID] = entry
	j.requests[requestKey] = entry.ID
	j.active[addressKey] = entry.ID
	go func() {
		defer cancel()
		err := j.run(ctx, network, address, amount, func(progress faucet.Progress) {
			j.mu.Lock()
			defer j.mu.Unlock()
			entry.Session = progress.Session
			if progress.Submitted {
				entry.State = operations.FaucetJobSubmitted
			}
			if progress.Rejected {
				entry.State = operations.FaucetJobFailed
			}
			if progress.Result != nil {
				entry.ClaimHash = progress.Result.ClaimHash
				entry.AmountWei = progress.Result.AmountWei
				entry.BlockNumber = progress.Result.BlockNumber
				if progress.Result.Confirmed {
					entry.State = operations.FaucetJobConfirmed
				}
			}
		})
		j.mu.Lock()
		defer j.mu.Unlock()
		entry.Terminal = true
		entry.finishedAt = time.Now()
		delete(j.active, addressKey)
		if err != nil {
			entry.Error = err.Error()
			if entry.State == operations.FaucetJobMining {
				entry.State = operations.FaucetJobFailed
			}
		}
	}()
	return entry.FaucetJob, http.StatusOK, nil
}

func (j *faucetJobs) get(id, owner string) (operations.FaucetJob, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.prune(time.Now())
	entry, ok := j.jobs[id]
	if !ok || entry.owner != owner {
		return operations.FaucetJob{}, false
	}
	return entry.FaucetJob, true
}

func (j *faucetJobs) recover(id string, result *faucet.Result, err error) operations.FaucetJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	entry := j.jobs[id]
	if entry == nil {
		return operations.FaucetJob{}
	}
	if result != nil {
		entry.ClaimHash = result.ClaimHash
		entry.AmountWei = result.AmountWei
		entry.BlockNumber = result.BlockNumber
		if result.Confirmed {
			entry.State = operations.FaucetJobConfirmed
			entry.Error = ""
		}
	}
	if err != nil {
		entry.State = operations.FaucetJobFailed
		entry.Error = err.Error()
	}
	return entry.FaucetJob
}

func (j *faucetJobs) stop() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closed = true
	for _, entry := range j.jobs {
		if !entry.Terminal {
			entry.cancel()
		}
	}
}

func (s *service) runFaucetJob(ctx context.Context, network, address string, amount *big.Int, update func(faucet.Progress)) error {
	client := faucet.NewWithTransport(&proxyFaucetTransport{s: s, network: network})
	result, err := client.ClaimAmountWithProgress(ctx, address, amount, update)
	if err != nil {
		return err
	}
	for {
		if err := s.awaitFaucetReceipt(ctx, network, result); err != nil {
			update(faucet.Progress{Session: result.Session, Rejected: true, Result: result})
			return err
		}
		update(faucet.Progress{Session: result.Session, Submitted: true, Result: result})
		if result.Confirmed {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}
