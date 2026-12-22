package server

import (
	"sort"
	"strings"

	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/textmatch"
	"github.com/ethpandaops/panda/runbooks"
)

const (
	defaultResolveLimit = 8
	minResolveScore     = 0.2
)

func (s *service) resolveResources(query string, limit int) []serverapi.ResourceCandidate {
	if limit <= 0 {
		limit = defaultResolveLimit
	}

	q := textmatch.NewQuery(refContent(query))

	byURI := map[string]*serverapi.ResourceCandidate{}

	add := func(uri, title, desc, kind string, score float64) {
		if uri == "" || score <= 0 {
			return
		}

		if existing, ok := byURI[uri]; ok {
			if score > existing.Score {
				existing.Score = score
			}

			return
		}

		byURI[uri] = &serverapi.ResourceCandidate{
			URI:         uri,
			Title:       title,
			Description: desc,
			Kind:        kind,
			Score:       score,
		}
	}

	if s.resourceRegistry != nil {
		for _, res := range s.resourceRegistry.ListStatic() {
			add(res.URI, res.Name, res.Description, "resource",
				q.Score(res.URI, res.Name, res.Description))
		}
	}

	if s.runbookRegistry != nil {
		for _, rb := range s.runbookRegistry.All() {
			uri := runbooks.RefURI(rb)
			add(uri, rb.Name, rb.Description, "runbook",
				q.Score(uri, rb.Name, rb.Description))
		}
	}

	if s.specsRegistry != nil {
		for _, spec := range s.specsRegistry.AllSpecs() {
			uri := "consensus-specs://" + spec.Fork + "/" + spec.Topic
			label := spec.Fork + " " + spec.Topic
			add(uri, spec.Title, label, "consensus-spec",
				q.Score(uri, spec.Title, label))
		}
	}

	candidates := make([]serverapi.ResourceCandidate, 0, len(byURI))
	for _, c := range byURI {
		if c.Score >= minResolveScore {
			candidates = append(candidates, *c)
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}

		return candidates[i].URI < candidates[j].URI
	})

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	return candidates
}

func refContent(s string) string {
	if _, after, ok := strings.Cut(s, "://"); ok {
		return after
	}

	return s
}
