package resource

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/embedding"
	"github.com/ethpandaops/panda/pkg/types"
)

const exactNumberScore = 1.0

type EIPSearchResult struct {
	EIP   types.EIP `json:"eip"`
	Score float64   `json:"similarity_score"`
}

type indexedEIPChunk struct {
	EIPIdx int
	Vector []float32
}

type EIPIndex struct {
	embedder embedding.Embedder
	chunks   []indexedEIPChunk
	eips     []types.EIP
}

func NewEIPIndex(
	log logrus.FieldLogger,
	embedder embedding.Embedder,
	eips []types.EIP,
) (*EIPIndex, error) {
	log = log.WithField("component", "eip_index")

	eipIndices := make([]int, 0, len(eips)*2)
	texts := make([]string, 0, len(eips)*2)

	for eipIdx, eip := range eips {
		for _, chunk := range chunkEIP(eip) {
			eipIndices = append(eipIndices, eipIdx)
			texts = append(texts, chunk)
		}
	}

	log.WithFields(logrus.Fields{
		"eip_count":    len(eips),
		"total_chunks": len(texts),
	}).Info("Embedding EIP chunks")

	vectors, err := embedder.EmbedBatch(texts)
	if err != nil {
		return nil, fmt.Errorf("batch embedding EIP chunks: %w", err)
	}

	chunks := make([]indexedEIPChunk, len(eipIndices))
	for i, eipIdx := range eipIndices {
		chunks[i] = indexedEIPChunk{
			EIPIdx: eipIdx,
			Vector: vectors[i],
		}
	}

	log.WithFields(logrus.Fields{
		"eip_count": len(eips),
		"chunks":    len(chunks),
	}).Info("EIP index built")

	return &EIPIndex{
		embedder: embedder,
		chunks:   chunks,
		eips:     eips,
	}, nil
}

func (idx *EIPIndex) Search(query string, limit int) ([]EIPSearchResult, error) {
	queryVec, err := idx.embedder.Embed(query)
	if err != nil {
		return nil, fmt.Errorf("embedding query: %w", err)
	}

	type scored struct {
		eipIdx int
		score  float64
	}

	chunkScores := make([]scored, 0, len(idx.chunks))
	for _, chunk := range idx.chunks {
		chunkScores = append(chunkScores, scored{
			eipIdx: chunk.EIPIdx,
			score:  dotProduct(queryVec, chunk.Vector),
		})
	}

	bestByEIP := make(map[int]float64, len(idx.eips))
	for _, s := range chunkScores {
		if s.score > bestByEIP[s.eipIdx] {
			bestByEIP[s.eipIdx] = s.score
		}
	}

	if num := extractEIPNumber(query); num > 0 {
		for eipIdx, eip := range idx.eips {
			if eip.Number == num {
				bestByEIP[eipIdx] = exactNumberScore
			}
		}
	}

	if len(query) > 4 {
		lowerQuery := strings.ToLower(query)

		for eipIdx, eip := range idx.eips {
			if containsText(eip, lowerQuery) {
				if existing, ok := bestByEIP[eipIdx]; ok {
					bestByEIP[eipIdx] = existing + textMatchBoost
				} else {
					bestByEIP[eipIdx] = textMatchBase
				}
			}
		}
	}

	results := make([]scored, 0, len(bestByEIP))
	for eipIdx, score := range bestByEIP {
		results = append(results, scored{eipIdx: eipIdx, score: score})
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].score > results[j].score
	})

	if limit > len(results) {
		limit = len(results)
	}

	out := make([]EIPSearchResult, 0, limit)
	for _, s := range results[:limit] {
		out = append(out, EIPSearchResult{
			EIP:   idx.eips[s.eipIdx],
			Score: s.score,
		})
	}

	return out, nil
}

func chunkEIP(eip types.EIP) []string {
	body := stripForEmbedding(eip.Content)
	fullText := eip.Title + ". " + eip.Description + "\n" + body

	if len(fullText) <= maxEmbedChars {
		return []string{fullText}
	}

	prefix := eip.Title + ". "
	paragraphs := strings.Split(body, "\n\n")

	var chunks []string

	current := prefix + eip.Description

	for _, para := range paragraphs {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}

		if len(current)+len(para)+1 <= maxEmbedChars {
			current += "\n" + para
		} else {
			if current != "" {
				chunks = append(chunks, truncate(current, maxEmbedChars))
			}

			current = prefix + para
		}
	}

	if current != "" {
		chunks = append(chunks, truncate(current, maxEmbedChars))
	}

	if len(chunks) == 0 {
		chunks = []string{truncate(fullText, maxEmbedChars)}
	}

	return chunks
}

func containsText(eip types.EIP, lowerQuery string) bool {
	return strings.Contains(strings.ToLower(eip.Title), lowerQuery) ||
		strings.Contains(strings.ToLower(eip.Description), lowerQuery) ||
		strings.Contains(strings.ToLower(eip.Content), lowerQuery)
}

var eipNumberRe = regexp.MustCompile(`(?i)eip[- ]?(\d+)`)

func extractEIPNumber(query string) int {
	if m := eipNumberRe.FindStringSubmatch(query); len(m) == 2 {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			return n
		}
	}

	if n, err := strconv.Atoi(strings.TrimSpace(query)); err == nil && n > 0 {
		return n
	}

	return 0
}
