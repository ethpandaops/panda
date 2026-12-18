package textmatch

import "strings"

type Query struct {
	tokens   map[string]struct{}
	trigrams map[string]struct{}
}

func NewQuery(s string) Query {
	return Query{
		tokens:   tokenSet(s),
		trigrams: trigramSet(normalizeText(s)),
	}
}

func (q Query) Score(fields ...string) float64 {
	if len(q.tokens) == 0 {
		return 0
	}

	best := 0.0

	for _, field := range fields {
		if field == "" {
			continue
		}

		norm := normalizeText(field)

		score := jaccard(q.tokens, tokenSet(field))
		if dice := diceCoefficient(q.trigrams, trigramSet(norm)); dice > score {
			score = dice
		}

		if containsAllTokens(norm, q.tokens) {
			score += 0.3
		}

		if score > best {
			best = score
		}
	}

	if best > 1 {
		best = 1
	}

	return best
}

func normalizeText(s string) string {
	var b strings.Builder

	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}

	return strings.Join(strings.Fields(b.String()), " ")
}

func tokenSet(s string) map[string]struct{} {
	fields := strings.Fields(normalizeText(s))
	out := make(map[string]struct{}, len(fields))

	for _, tok := range fields {
		out[tok] = struct{}{}
	}

	return out
}

func containsAllTokens(normalized string, tokens map[string]struct{}) bool {
	for tok := range tokens {
		if !strings.Contains(normalized, tok) {
			return false
		}
	}

	return len(tokens) > 0
}

func trigramSet(normalized string) map[string]struct{} {
	r := []rune(strings.ReplaceAll(normalized, " ", ""))

	if len(r) < 3 {
		out := make(map[string]struct{}, 1)
		if len(r) > 0 {
			out[string(r)] = struct{}{}
		}

		return out
	}

	out := make(map[string]struct{}, len(r)-2)
	for i := 0; i+3 <= len(r); i++ {
		out[string(r[i:i+3])] = struct{}{}
	}

	return out
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}

	inter := 0

	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}

	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}

	return float64(inter) / float64(union)
}

func diceCoefficient(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}

	inter := 0

	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}

	return 2 * float64(inter) / float64(len(a)+len(b))
}
