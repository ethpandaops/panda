package embedding

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/cache"
)

const (
	remoteEmbedTimeout = 2 * time.Minute
	maxBatchSize       = 500

	embedPathV1      = "/embed"
	embedCheckPathV1 = "/embed/check"
	embedPathV2      = "/v2/embedding"
	embedCheckPathV2 = "/v2/embedding/check"
	embedPathV3      = "/v3/embedding"
	embedCheckPathV3 = "/v3/embedding/check"

	taskQuery    = "query"
	taskDocument = "document"
)

type embedCheckRequest struct {
	Hashes []string `json:"hashes"`
	Task   string   `json:"task,omitempty"`
}

type embedCheckResponse struct {
	Model      string        `json:"model"`
	Dimensions int           `json:"dimensions"`
	Cached     []embedResult `json:"cached"`
}

type embedRequest struct {
	Items []embedItem `json:"items"`
	Task  string      `json:"task,omitempty"`
}

type embedItem struct {
	Hash string `json:"hash"`
	Text string `json:"text"`
}

type embedResponse struct {
	Results    []embedResult `json:"results"`
	Model      string        `json:"model"`
	Dimensions int           `json:"dimensions"`
}

type embedResult struct {
	Hash   string    `json:"hash"`
	Vector []float32 `json:"vector"`
}

type RemoteEmbedder struct {
	log          logrus.FieldLogger
	proxyURL     string
	httpClient   *http.Client
	tokenFn      func() string
	invalidateFn func()
	localCache   cache.Cache
	model        string
	dimensions   int
	protocol     Protocol
	progressFn   func(completed, total int)
}

var _ Embedder = (*RemoteEmbedder)(nil)

// NewRemote creates a RemoteEmbedder for the negotiated embedding space.
// tokenFn is called on each request to get the current auth token, and
// invalidateFn drops the cached token so a 401/403 can be retried with a fresh
// one (it may be nil to disable the retry).
// localCache is optional — when set, embedding vectors are cached locally
// using protocol-specific keys to avoid proxy round-trips.
func NewRemote(
	log logrus.FieldLogger,
	proxyURL string,
	tokenFn func() string,
	invalidateFn func(),
	localCache cache.Cache,
	model string,
	dimensions int,
	protocol Protocol,
) *RemoteEmbedder {
	return &RemoteEmbedder{
		log:          log.WithField("component", "remote-embedder"),
		proxyURL:     proxyURL,
		httpClient:   &http.Client{Timeout: remoteEmbedTimeout},
		tokenFn:      tokenFn,
		invalidateFn: invalidateFn,
		localCache:   localCache,
		model:        model,
		dimensions:   dimensions,
		protocol:     protocol,
	}
}

func (e *RemoteEmbedder) Model() string {
	return e.model
}

func (e *RemoteEmbedder) OnProgress(fn func(completed, total int)) {
	e.progressFn = fn
}

func (e *RemoteEmbedder) Embed(text string) ([]float32, error) {
	vectors, err := e.embedAll([]string{text}, e.queryTask())
	if err != nil {
		return nil, err
	}

	if len(vectors) == 0 {
		return nil, fmt.Errorf("no embeddings returned")
	}

	return vectors[0], nil
}

func (e *RemoteEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	return e.embedAll(texts, e.documentTask())
}

func (e *RemoteEmbedder) EmbedQueryBatch(texts []string) ([][]float32, error) {
	return e.embedAll(texts, e.queryTask())
}

func (e *RemoteEmbedder) queryTask() string {
	if e.protocol == ProtocolV3 {
		return taskQuery
	}

	return ""
}

func (e *RemoteEmbedder) documentTask() string {
	if e.protocol == ProtocolV3 {
		return taskDocument
	}

	return ""
}

func (e *RemoteEmbedder) embedAll(texts []string, task string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	hashes := make([]string, len(texts))
	hashToIndices := make(map[string][]int, len(texts))

	for i, text := range texts {
		h := sha256Hex(text)
		hashes[i] = h
		hashToIndices[h] = append(hashToIndices[h], i)
	}

	if len(texts) == 1 {
		if e.localCache != nil {
			key := e.localCacheKey(task, hashes[0])

			data, found, err := e.localCache.Get(context.Background(), key)
			if err == nil && found {
				var vec []float32
				if err := json.Unmarshal(data, &vec); err == nil {
					return [][]float32{vec}, nil
				}
			}
		}

		vecs, err := e.embedDirect(texts, hashes, hashToIndices, task)
		if err != nil {
			return nil, err
		}

		if e.localCache != nil && len(vecs) == 1 && vecs[0] != nil {
			toCache := make(map[string][]byte, 1)
			e.queueLocalCache(toCache, task, hashes[0], vecs[0])

			if len(toCache) > 0 {
				_ = e.localCache.SetMulti(context.Background(), toCache)
			}
		}

		return vecs, err
	}

	vectors := make([][]float32, len(texts))

	var localHits int

	if e.localCache != nil {
		cacheKeys := make([]string, len(texts))
		for i, h := range hashes {
			cacheKeys[i] = e.localCacheKey(task, h)
		}

		cached, err := e.localCache.GetMulti(context.Background(), cacheKeys)
		if err != nil {
			e.log.WithError(err).Warn("Local cache read failed, falling through to proxy")
		} else {
			for i, key := range cacheKeys {
				if data, ok := cached[key]; ok {
					var vec []float32
					if err := json.Unmarshal(data, &vec); err != nil {
						e.log.WithError(err).Debug("Local cache entry corrupt, will re-fetch")

						continue
					}

					vectors[i] = vec
					localHits++
				}
			}
		}

		if localHits > 0 {
			e.log.WithFields(logrus.Fields{
				"total":      len(texts),
				"local_hits": localHits,
			}).Info("Local embedding cache hits")
		}
	}

	e.reportProgress(localHits, len(texts))

	var remoteIndices []int

	for i, v := range vectors {
		if v == nil {
			remoteIndices = append(remoteIndices, i)
		}
	}

	if len(remoteIndices) == 0 {
		return vectors, nil
	}

	totalBatches := (len(remoteIndices) + maxBatchSize - 1) / maxBatchSize
	toCache := make(map[string][]byte, len(remoteIndices))

	for batchStart := 0; batchStart < len(remoteIndices); batchStart += maxBatchSize {
		batchEnd := min(batchStart+maxBatchSize, len(remoteIndices))
		batchIndices := remoteIndices[batchStart:batchEnd]
		batchNum := batchStart/maxBatchSize + 1

		if totalBatches > 1 {
			e.log.WithFields(logrus.Fields{
				"batch":        fmt.Sprintf("%d/%d", batchNum, totalBatches),
				"items":        len(batchIndices),
				"remote_total": len(remoteIndices),
			}).Info("Embedding batch via proxy")
		}

		batchHashes := make([]string, len(batchIndices))
		for j, idx := range batchIndices {
			batchHashes[j] = hashes[idx]
		}

		cached, err := e.checkCached(batchHashes, task)
		if err != nil {
			e.log.WithError(err).Warn("Proxy cache check failed, embedding all items")

			cached = nil
		}

		cachedHashSet := make(map[string][]float32, len(cached))
		for _, result := range cached {
			cachedHashSet[result.Hash] = result.Vector
		}

		var missItems []embedItem

		for _, idx := range batchIndices {
			if vec, ok := cachedHashSet[hashes[idx]]; ok {
				vectors[idx] = vec

				e.queueLocalCache(toCache, task, hashes[idx], vec)
			} else {
				missItems = append(missItems, embedItem{Hash: hashes[idx], Text: texts[idx]})
			}
		}

		if len(missItems) > 0 {
			e.log.WithFields(logrus.Fields{
				"total":  len(batchIndices),
				"cached": len(batchIndices) - len(missItems),
				"misses": len(missItems),
			}).Info("Proxy cache stats")

			resp, err := e.callEmbed(missItems, task)
			if err != nil {
				return nil, fmt.Errorf("embedding batch %d/%d: %w", batchNum, totalBatches, err)
			}

			for _, result := range resp.Results {
				for _, idx := range hashToIndices[result.Hash] {
					vectors[idx] = result.Vector
				}

				e.queueLocalCache(toCache, task, result.Hash, result.Vector)
			}
		}

		e.reportProgress(localHits+batchEnd, len(texts))
	}

	if e.localCache != nil && len(toCache) > 0 {
		if err := e.localCache.SetMulti(context.Background(), toCache); err != nil {
			e.log.WithError(err).Warn("Failed to write local embedding cache")
		} else {
			e.log.WithField("entries", len(toCache)).Info("Wrote vectors to local cache")
		}
	}

	for i, v := range vectors {
		if v == nil {
			return nil, fmt.Errorf("missing embedding for text at index %d", i)
		}
	}

	return vectors, nil
}

func (e *RemoteEmbedder) Close() error {
	if e.localCache != nil {
		return e.localCache.Close()
	}

	return nil
}

func (e *RemoteEmbedder) reportProgress(completed, total int) {
	if e.progressFn != nil {
		e.progressFn(completed, total)
	}
}

func (e *RemoteEmbedder) embedPath() string {
	switch e.protocol {
	case ProtocolV3:
		return embedPathV3
	case ProtocolV2:
		return embedPathV2
	default:
		return embedPathV1
	}
}

func (e *RemoteEmbedder) checkPath() string {
	switch e.protocol {
	case ProtocolV3:
		return embedCheckPathV3
	case ProtocolV2:
		return embedCheckPathV2
	default:
		return embedCheckPathV1
	}
}

func (e *RemoteEmbedder) localCacheKey(task, textHash string) string {
	switch e.protocol {
	case ProtocolV3:
		return e.model + ":" + strconv.Itoa(e.dimensions) + ":" + task + ":" + textHash
	case ProtocolV2:
		return e.model + ":" + strconv.Itoa(e.dimensions) + ":" + textHash
	default:
		return e.model + ":" + textHash
	}
}

func (e *RemoteEmbedder) queueLocalCache(toCache map[string][]byte, task, textHash string, vec []float32) {
	if e.localCache == nil {
		return
	}

	data, err := json.Marshal(vec)
	if err != nil {
		return
	}

	toCache[e.localCacheKey(task, textHash)] = data
}

func (e *RemoteEmbedder) embedDirect(
	texts []string,
	hashes []string,
	hashToIndices map[string][]int,
	task string,
) ([][]float32, error) {
	items := make([]embedItem, len(texts))
	for i, text := range texts {
		items[i] = embedItem{Hash: hashes[i], Text: text}
	}

	resp, err := e.callEmbed(items, task)
	if err != nil {
		return nil, err
	}

	vectors := make([][]float32, len(texts))
	for _, result := range resp.Results {
		for _, idx := range hashToIndices[result.Hash] {
			vectors[idx] = result.Vector
		}
	}

	for i, v := range vectors {
		if v == nil {
			return nil, fmt.Errorf("missing embedding for text at index %d", i)
		}
	}

	return vectors, nil
}

func (e *RemoteEmbedder) doWithAuthRetry(path string, jsonBody []byte) (*http.Response, error) {
	send := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(
			context.Background(), http.MethodPost, e.proxyURL+path, bytes.NewReader(jsonBody),
		)
		if err != nil {
			return nil, err
		}

		req.Header.Set("Content-Type", "application/json")

		if e.tokenFn != nil {
			if token := e.tokenFn(); token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}

		return e.httpClient.Do(req)
	}

	resp, err := send()
	if err != nil {
		return nil, err
	}

	if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && e.invalidateFn != nil {
		_ = resp.Body.Close()
		e.invalidateFn()

		return send()
	}

	return resp, nil
}

func (e *RemoteEmbedder) verifyEmbeddingSpace(model string, dimensions int) error {
	if e.protocol == ProtocolV1 {
		return nil
	}

	if model != e.model {
		return fmt.Errorf(
			"proxy embedding space changed: serving %s/%d, expected %s/%d — re-resolve the space and re-index",
			model, dimensions, e.model, e.dimensions,
		)
	}

	if e.protocol == ProtocolV2 && dimensions == 0 {
		return nil
	}

	if dimensions != e.dimensions {
		return fmt.Errorf(
			"proxy embedding space changed: serving %s/%d, expected %s/%d — re-resolve the space and re-index",
			model, dimensions, e.model, e.dimensions,
		)
	}

	return nil
}

func (e *RemoteEmbedder) checkCached(hashes []string, task string) ([]embedResult, error) {
	req := embedCheckRequest{Hashes: hashes}
	if e.protocol == ProtocolV3 {
		req.Task = task
	}

	reqBody, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshaling check request: %w", err)
	}

	resp, err := e.doWithAuthRetry(e.checkPath(), reqBody)
	if err != nil {
		return nil, fmt.Errorf("calling embed check: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)

		return nil, fmt.Errorf("embed check returned status %d: %s", resp.StatusCode, string(body))
	}

	var checkResp embedCheckResponse
	if err := json.NewDecoder(resp.Body).Decode(&checkResp); err != nil {
		return nil, fmt.Errorf("decoding check response: %w", err)
	}

	if err := e.verifyEmbeddingSpace(checkResp.Model, checkResp.Dimensions); err != nil {
		return nil, err
	}

	return checkResp.Cached, nil
}

func (e *RemoteEmbedder) callEmbed(items []embedItem, task string) (*embedResponse, error) {
	req := embedRequest{Items: items}
	if e.protocol == ProtocolV3 {
		req.Task = task
	}

	reqBody, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshaling embed request: %w", err)
	}

	resp, err := e.doWithAuthRetry(e.embedPath(), reqBody)
	if err != nil {
		return nil, fmt.Errorf("calling proxy embed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)

		return nil, fmt.Errorf("proxy embed returned status %d: %s", resp.StatusCode, string(body))
	}

	var embedResp embedResponse
	if err := json.NewDecoder(resp.Body).Decode(&embedResp); err != nil {
		return nil, fmt.Errorf("decoding embed response: %w", err)
	}

	if err := e.verifyEmbeddingSpace(embedResp.Model, embedResp.Dimensions); err != nil {
		return nil, err
	}

	return &embedResp, nil
}

func sha256Hex(text string) string {
	h := sha256.Sum256([]byte(text))

	return fmt.Sprintf("%x", h)
}
