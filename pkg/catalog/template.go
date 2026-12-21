package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"text/template"
	"text/template/parse"
	"time"
)

const (
	templateLimit = 16 << 10
	formatWidth   = 4096
	textFunc      = "_text"
)

var (
	outputLimit   int64 = 64 << 20
	renderTimeout       = 10 * time.Second
)

type budget struct {
	deadline time.Time
	left     atomic.Int64
}

func newBudget() *budget {
	b := &budget{deadline: time.Now().Add(renderTimeout)}
	b.left.Store(outputLimit)

	return b
}

func (b *budget) charge(n int) error {
	if b.left.Add(-int64(n)) < 0 {
		return errOutputLimit
	}

	if time.Now().After(b.deadline) {
		return errRenderTimeout
	}

	return nil
}

func (b *budget) string(s string) (string, error) {
	if err := b.charge(len(s)); err != nil {
		return "", err
	}

	return s, nil
}

var builtins = []string{"and", "or", "not", "eq", "ne", "lt", "le", "gt", "ge", "len", "index", "slice", "print", "printf"}

// Formatters are the only functions a template may call besides the
// comparison, logic, len, index, slice, print and printf builtins.
var Formatters = []string{
	"gwei", "epoch", "quantity", "unix", "utc", "json", "join", "default", "upper", "lower",
	"add", "sum", "decimals", "contains", "filter", "limit", "sortby", "pluck", "uniq", "entries", "labels",
	"pretty", "required", "option",
}

func formatterFuncs(options map[string]any, b *budget) template.FuncMap {
	return template.FuncMap{
		textFunc:   text,
		"print":    func(args ...any) (string, error) { return b.print(args) },
		"printf":   b.printf,
		"gwei":     gwei,
		"epoch":    epoch,
		"quantity": quantity,
		"unix":     unix,
		"utc":      utc,
		"json":     func(v any) (string, error) { return b.charged(compactJSON(v)) },
		"join":     b.join,
		"default":  defaultValue,
		"upper":    func(v any) (string, error) { return b.string(strings.ToUpper(text(v))) },
		"lower":    func(v any) (string, error) { return b.string(strings.ToLower(text(v))) },
		"add":      add,
		"sum":      sum,
		"contains": func(v, sub any) bool { return strings.Contains(strings.ToLower(text(v)), strings.ToLower(text(sub))) },
		"filter":   filter,
		"limit":    limit,
		"sortby":   sortBy,
		"pluck":    pluck,
		"uniq":     uniq,
		"entries":  entries,
		"decimals": decimals,
		"pretty":   func(v any) (string, error) { return b.charged(pretty(v)) },
		"required": required,
		"labels":   func(v any) (string, error) { return b.charged(labels(v)) },
		"option":   func(name string) any { return options[name] },
	}
}

func (b *budget) charged(s string, err error) (string, error) {
	if err != nil {
		return "", err
	}

	return b.string(s)
}

func stringBytes(args []any) int {
	n := 0

	for _, arg := range args {
		if s, ok := arg.(string); ok {
			n += len(s)
		}
	}

	return n
}

func (b *budget) print(args []any) (string, error) {
	if err := b.charge(stringBytes(args)); err != nil {
		return "", err
	}

	return b.string(fmt.Sprint(args...))
}

const formatSize = `(?:\[[0-9]+\])?(\*|[0-9]+)?`

var formatVerb = regexp.MustCompile(`%[-+# 0]*` + formatSize + `(?:\.` + formatSize + `)?`)

func (b *budget) printf(format string, args ...any) (string, error) {
	for _, verb := range formatVerb.FindAllStringSubmatch(format, -1) {
		for _, size := range verb[1:] {
			if n, err := strconv.Atoi(size); size == "*" || (err == nil && n > formatWidth) {
				return "", fmt.Errorf("printf width and precision are limited to %d", formatWidth)
			}
		}
	}

	if err := b.charge(len(format) + stringBytes(args)); err != nil {
		return "", err
	}

	return b.string(fmt.Sprintf(format, args...))
}

func compileTemplate(src string) (*template.Template, error) {
	return compileTemplateWith(src, nil, newBudget())
}

func compileTemplateWith(src string, options map[string]any, b *budget) (*template.Template, error) {
	if len(src) > templateLimit {
		return nil, fmt.Errorf("template is longer than %d bytes", templateLimit)
	}

	t, err := template.New("render").Option("missingkey=zero").Funcs(formatterFuncs(options, b)).Parse(src)
	if err != nil {
		return nil, err
	}

	if len(t.Templates()) > 1 {
		return nil, errors.New("templates may not define other templates")
	}

	if t.Tree == nil || t.Root == nil {
		return t, nil
	}

	if err := checkNode(t.Root); err != nil {
		return nil, err
	}

	rewriteNode(t.Tree, t.Root)

	return t, nil
}

func allowedIdent(name string) bool {
	return slices.Contains(builtins, name) || slices.Contains(Formatters, name)
}

func checkNode(node parse.Node) error {
	switch n := node.(type) {
	case nil, *parse.TextNode, *parse.CommentNode, *parse.BreakNode, *parse.ContinueNode, *parse.DotNode,
		*parse.FieldNode, *parse.VariableNode, *parse.StringNode, *parse.NumberNode, *parse.BoolNode, *parse.NilNode:
		return nil
	case *parse.ListNode:
		if n == nil {
			return nil
		}

		for _, child := range n.Nodes {
			if err := checkNode(child); err != nil {
				return err
			}
		}

		return nil
	case *parse.ActionNode:
		return checkNode(n.Pipe)
	case *parse.PipeNode:
		if n == nil {
			return nil
		}

		for _, cmd := range n.Cmds {
			if err := checkNode(cmd); err != nil {
				return err
			}
		}

		return nil
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if err := checkNode(arg); err != nil {
				return err
			}
		}

		return nil
	case *parse.ChainNode:
		return checkNode(n.Node)
	case *parse.IdentifierNode:
		if !allowedIdent(n.Ident) {
			return fmt.Errorf("function %q is not one of the formatters", n.Ident)
		}

		return nil
	case *parse.IfNode:
		return checkBranch(n.Pipe, n.List, n.ElseList)
	case *parse.RangeNode:
		return checkBranch(n.Pipe, n.List, n.ElseList)
	case *parse.WithNode:
		return checkBranch(n.Pipe, n.List, n.ElseList)
	default:
		return fmt.Errorf("%s is not allowed in a template", node)
	}
}

func checkBranch(pipe *parse.PipeNode, list, elseList *parse.ListNode) error {
	return errors.Join(checkNode(pipe), checkNode(list), checkNode(elseList))
}

func rewriteNode(tree *parse.Tree, node parse.Node) {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}

		for _, child := range n.Nodes {
			rewriteNode(tree, child)
		}
	case *parse.TextNode:
		n.Text = []byte(sanitizeText(string(n.Text)))
	case *parse.ActionNode:
		if len(n.Pipe.Decl) > 0 {
			return
		}

		ident := parse.NewIdentifier(textFunc).SetTree(tree).SetPos(n.Pos)
		n.Pipe.Cmds = append(n.Pipe.Cmds, &parse.CommandNode{NodeType: parse.NodeCommand, Pos: n.Pos, Args: []parse.Node{ident}})
	case *parse.IfNode:
		rewriteNode(tree, n.List)
		rewriteNode(tree, n.ElseList)
	case *parse.RangeNode:
		rewriteNode(tree, n.List)
		rewriteNode(tree, n.ElseList)
	case *parse.WithNode:
		rewriteNode(tree, n.List)
		rewriteNode(tree, n.ElseList)
	}
}

var (
	errOutputLimit   = fmt.Errorf("the rendered answer is longer than %d bytes", outputLimit)
	errRenderTimeout = fmt.Errorf("rendering the answer took longer than %s", renderTimeout)
)

type limitedWriter struct {
	w io.Writer
	b *budget
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if err := l.b.charge(len(p)); err != nil {
		return 0, err
	}

	return l.w.Write(p)
}

func runTemplate(src string, data any, options map[string]any, b *budget) (string, error) {
	t, err := compileTemplateWith(src, options, b)
	if err != nil {
		return "", err
	}

	return execute(t, data, b)
}

// Expand runs a template from a catalog over data, such as the arguments a
// command sent, and returns its output with control characters removed.
func Expand(src string, data any) (string, error) {
	if src == "" {
		return "", nil
	}

	out, err := runTemplate(src, data, nil, newBudget())

	return sanitizeText(out), err
}

func execute(t *template.Template, data any, b *budget) (string, error) {
	type result struct {
		out string
		err error
	}

	done := make(chan result, 1)

	go func() {
		var buf bytes.Buffer

		err := t.Execute(&limitedWriter{w: &buf, b: b}, data)
		done <- result{buf.String(), err}
	}()

	timer := time.NewTimer(time.Until(b.deadline))
	defer timer.Stop()

	select {
	case r := <-done:
		return r.out, r.err
	case <-timer.C:
		return "", errRenderTimeout
	}
}

func text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return sanitizeValue(v)
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return sanitizeValue(fmt.Sprint(v))
		}

		return sanitizeValue(string(data))
	}
}

func integer(v any) (*big.Int, bool) {
	switch v := v.(type) {
	case int:
		return big.NewInt(int64(v)), true
	case int64:
		return big.NewInt(v), true
	case uint64:
		return new(big.Int).SetUint64(v), true
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) {
			return nil, false
		}

		n, _ := big.NewFloat(v).Int(nil)

		return n, true
	case string:
		return new(big.Int).SetString(strings.TrimSpace(v), 10)
	default:
		return nil, false
	}
}

func float(v any) (float64, bool) {
	switch v := v.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)

		return f, err == nil
	default:
		return 0, false
	}
}

func gwei(v any) (string, error) {
	n, ok := integer(v)
	if !ok {
		return "", fmt.Errorf("gwei of %v, which is not a whole number", text(v))
	}

	whole, fraction := new(big.Int).QuoRem(n, big.NewInt(1e9), new(big.Int))
	digits := strings.TrimRight(fmt.Sprintf("%09d", fraction.Int64()), "0")

	if digits == "" {
		return whole.String() + " ETH", nil
	}

	return whole.String() + "." + digits + " ETH", nil
}

func epoch(v any) string {
	if n, ok := v.(uint64); ok && n == math.MaxUint64 {
		return "not set"
	}

	return text(v)
}

func quantity(v any) string {
	s := text(v)

	n, ok := new(big.Int).SetString(strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X"), 16)
	if !ok || !strings.HasPrefix(strings.ToLower(s), "0x") {
		return s
	}

	return n.String()
}

func unix(v any) string {
	seconds, ok := float(v)
	if !ok || seconds <= 0 || seconds > 1e12 {
		return "-"
	}

	return time.UnixMilli(int64(math.Round(seconds * 1000))).UTC().Format(time.RFC3339Nano)
}

func utc(v any) string {
	s := text(v)

	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}

	return t.UTC().Format(time.RFC3339)
}

func decimals(places int, v any) (string, error) {
	f, ok := float(v)
	if !ok {
		return "", fmt.Errorf("decimals of %s, which is not a number", text(v))
	}

	return strconv.FormatFloat(f, 'f', max(0, min(places, 18)), 64), nil
}

func pretty(v any) (string, error) {
	if s, ok := v.(string); ok {
		return sanitizeValue(s), nil
	}

	data, err := json.MarshalIndent(v, "", "  ")

	return sanitizeText(string(data)), err
}

type requiredError struct{ message string }

func (e *requiredError) Error() string { return e.message }

func required(message string, v any) (any, error) {
	if s, ok := v.(string); v == nil || ok && strings.TrimSpace(s) == "" {
		return nil, &requiredError{sanitizeValue(message)}
	}

	return v, nil
}

func compactJSON(v any) (string, error) {
	data, err := json.Marshal(v)

	return sanitizeValue(string(data)), err
}

func list(v any) ([]any, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case []any:
		return v, nil
	default:
		return nil, fmt.Errorf("%s is not a list", text(v))
	}
}

func (b *budget) join(v any, sep string) (string, error) {
	items, err := list(v)
	if err != nil {
		return "", err
	}

	parts := make([]string, len(items))
	size := len(sep) * max(len(items)-1, 0)

	for i, item := range items {
		parts[i] = text(item)
		size += len(parts[i])
	}

	if err := b.charge(size); err != nil {
		return "", err
	}

	return strings.Join(parts, sep), nil
}

func defaultValue(fallback, v any) any {
	if v == nil || v == "" {
		return fallback
	}

	return v
}

func plainInteger(n *big.Int) any {
	if n.IsInt64() {
		return n.Int64()
	}

	return n.String()
}

func add(a, b any) (any, error) {
	x, okA := integer(a)
	y, okB := integer(b)

	if !okA || !okB {
		return nil, fmt.Errorf("add %s and %s, which are not both whole numbers", text(a), text(b))
	}

	return plainInteger(new(big.Int).Add(x, y)), nil
}

func sum(v any) (any, error) {
	items, err := list(v)
	if err != nil {
		return nil, err
	}

	total := new(big.Int)

	for _, item := range items {
		n, ok := integer(item)
		if !ok {
			return nil, fmt.Errorf("sum of %s, which is not a whole number", text(item))
		}

		total.Add(total, n)
	}

	return plainInteger(total), nil
}

func filter(v, sub any) ([]any, error) {
	items, err := list(v)
	if err != nil {
		return nil, err
	}

	needle := strings.ToLower(strings.TrimSpace(text(sub)))
	if needle == "" {
		return items, nil
	}

	var kept []any

	for _, item := range items {
		if strings.Contains(strings.ToLower(text(item)), needle) {
			kept = append(kept, item)
		}
	}

	return kept, nil
}

func limit(v, n any) ([]any, error) {
	items, err := list(v)
	if err != nil {
		return nil, err
	}

	count, ok := integer(n)
	if !ok || count.Sign() <= 0 || !count.IsInt64() || count.Int64() >= int64(len(items)) {
		return items, nil
	}

	return items[:count.Int64()], nil
}

func field(item any, path string) any {
	for _, key := range strings.Split(path, ".") {
		m, ok := item.(map[string]any)
		if !ok {
			return nil
		}

		item = m[key]
	}

	return item
}

func compareValues(a, b any) int {
	if x, ok := float(a); ok {
		if y, ok := float(b); ok {
			switch {
			case x < y:
				return -1
			case x > y:
				return 1
			default:
				return 0
			}
		}
	}

	return strings.Compare(text(a), text(b))
}

func sortBy(v any, keys ...string) ([]any, error) {
	items, err := list(v)
	if err != nil {
		return nil, err
	}

	sorted := slices.Clone(items)
	sort.SliceStable(sorted, func(i, j int) bool {
		for _, key := range keys {
			if c := compareValues(field(sorted[i], key), field(sorted[j], key)); c != 0 {
				return c < 0
			}
		}

		return false
	})

	return sorted, nil
}

func pluck(v any, key string) ([]any, error) {
	items, err := list(v)
	if err != nil {
		return nil, err
	}

	values := make([]any, len(items))
	for i, item := range items {
		values[i] = field(item, key)
	}

	return values, nil
}

func uniq(v any) ([]any, error) {
	items, err := list(v)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}

	var kept []any

	for _, item := range items {
		if key := text(item); !seen[key] {
			seen[key] = true
			kept = append(kept, item)
		}
	}

	return kept, nil
}

func entries(v any) ([]any, error) {
	m, ok := v.(map[string]any)
	if !ok && v != nil {
		return nil, fmt.Errorf("entries of %s, which is not an object", text(v))
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	pairs := make([]any, len(keys))
	for i, k := range keys {
		pairs[i] = map[string]any{"key": k, "value": m[k]}
	}

	return pairs, nil
}

func labels(v any) (string, error) {
	m, ok := v.(map[string]any)
	if !ok && v != nil {
		return "", fmt.Errorf("labels of %s, which is not an object", text(v))
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%q", sanitizeValue(k), text(m[k]))
	}

	return "{" + strings.Join(parts, ", ") + "}", nil
}
