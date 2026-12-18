package resource

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/embedding"
	"github.com/ethpandaops/panda/pkg/types"
)

var tableNameRe = regexp.MustCompile(`(?i)(?:FROM|JOIN)\s+(?:\{?\w+\}?\.)?(\w+)`)

func extractTableNames(query string) []string {
	matches := tableNameRe.FindAllStringSubmatch(query, -1)
	seen := make(map[string]struct{})

	var tables []string

	for _, m := range matches {
		name := strings.ToLower(m[1])
		if _, ok := seen[name]; ok {
			continue
		}

		seen[name] = struct{}{}
		tables = append(tables, name)
	}

	return tables
}

type SearchResult struct {
	CategoryKey  string        `json:"category_key"`
	CategoryName string        `json:"category_name"`
	Example      types.Example `json:"example"`
	Score        float64       `json:"similarity_score"`
}

type indexedExample struct {
	CategoryKey  string
	CategoryName string
	Example      types.Example
	Vector       []float32
}

type ExampleIndex struct {
	embedder embedding.Embedder
	examples []indexedExample
}

func NewExampleIndex(
	log logrus.FieldLogger,
	embedder embedding.Embedder,
	categories map[string]types.ExampleCategory,
) (*ExampleIndex, error) {
	log = log.WithField("component", "example_index")

	var examples []indexedExample
	var texts []string

	for catKey, cat := range categories {
		for _, ex := range cat.Examples {
			var parts []string
			parts = append(parts, cat.Name+": "+ex.Name)
			parts = append(parts, ex.Description)

			if ex.Target != "" {
				parts = append(parts, "Target: "+ex.Target)
			}

			if tables := extractTableNames(ex.Query); len(tables) > 0 {
				parts = append(parts, "Tables: "+strings.Join(tables, ", "))
			}

			texts = append(texts, strings.Join(parts, ". "))

			examples = append(examples, indexedExample{
				CategoryKey:  catKey,
				CategoryName: cat.Name,
				Example:      ex,
			})
		}
	}

	log.WithField("example_count", len(examples)).Info("Embedding examples")

	vectors, err := embedder.EmbedBatch(texts)
	if err != nil {
		return nil, fmt.Errorf("batch embedding examples: %w", err)
	}

	for i := range examples {
		examples[i].Vector = vectors[i]
	}

	log.WithField("example_count", len(examples)).Info("Example index built")

	return &ExampleIndex{
		embedder: embedder,
		examples: examples,
	}, nil
}

func (idx *ExampleIndex) Search(query string, limit int) ([]SearchResult, error) {
	queryVec, err := idx.embedder.Embed(query)
	if err != nil {
		return nil, fmt.Errorf("embedding query: %w", err)
	}

	type scored struct {
		index int
		score float64
	}

	scores := make([]scored, 0, len(idx.examples))
	for i, ex := range idx.examples {
		scores = append(scores, scored{index: i, score: dotProduct(queryVec, ex.Vector)})
	}

	sort.Slice(scores, func(i, j int) bool {
		return scores[i].score > scores[j].score
	})

	if limit > len(scores) {
		limit = len(scores)
	}

	results := make([]SearchResult, 0, limit)
	for _, s := range scores[:limit] {
		ex := idx.examples[s.index]
		results = append(results, SearchResult{
			CategoryKey:  ex.CategoryKey,
			CategoryName: ex.CategoryName,
			Example:      ex.Example,
			Score:        s.score,
		})
	}

	return results, nil
}

func (idx *ExampleIndex) Close() error {
	return idx.embedder.Close()
}
