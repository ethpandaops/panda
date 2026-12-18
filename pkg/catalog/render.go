package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"text/template"
	"unicode"
	"unicode/utf8"
)

// Render kinds. JSON prints the answer as indented JSON. Template and Table
// print a JSON answer through a template or as a table. Media writes the
// answer's bytes as they came. Rows prints a tab-separated answer as JSON
// columns and rows.
const (
	RenderJSON     = "json"
	RenderTemplate = "template"
	RenderTable    = "table"
	RenderMedia    = "media"
	RenderRows     = "rows"
)

var renderKinds = []string{RenderJSON, RenderTemplate, RenderTable, RenderMedia, RenderRows}

// Render says how a command prints its answer for people. With -o json every
// JSON answer prints as JSON, whatever the hint.
type Render struct {
	Kind     string   `json:"kind"`
	Template string   `json:"template,omitempty"`
	Table    *Table   `json:"table,omitempty"`
	Notes    string   `json:"notes,omitempty"`
	Tabular  *Tabular `json:"tabular,omitempty"`
}

// Table prints the list at Rows, a dotted path into the answer, one row per
// item. Each column's Value is a template over the item. Empty prints instead
// of a table without rows; Header and Footer are templates over the answer
// printed around the table.
type Table struct {
	Rows    string   `json:"rows,omitempty"`
	Columns []Column `json:"columns"`
	Empty   string   `json:"empty,omitempty"`
	Header  string   `json:"header,omitempty"`
	Footer  string   `json:"footer,omitempty"`
}

type Column struct {
	Header string `json:"header"`
	Value  string `json:"value"`
}

// Tabular names the response header that says which format a media answer
// is in, and the formats that are tab-separated with a header line.
type Tabular struct {
	FormatHeader string   `json:"format_header"`
	Formats      []string `json:"formats"`
}

func (r Render) check() error {
	var errs []error

	if !slices.Contains(renderKinds, r.Kind) {
		return fmt.Errorf("kind %q is unknown", r.Kind)
	}

	if (r.Kind == RenderTemplate) != (r.Template != "") {
		errs = append(errs, errors.New("a template goes with kind template"))
	}

	if (r.Kind == RenderTable) != (r.Table != nil) {
		errs = append(errs, errors.New("a table goes with kind table"))
	}

	if r.Tabular != nil && r.Kind != RenderMedia && r.Kind != RenderRows {
		errs = append(errs, errors.New("tabular goes with kinds media and rows"))
	}

	if r.Kind == RenderRows && r.Tabular == nil {
		errs = append(errs, errors.New("kind rows needs tabular"))
	}

	if r.Tabular != nil && (http.CanonicalHeaderKey(r.Tabular.FormatHeader) == "" || len(r.Tabular.Formats) == 0) {
		errs = append(errs, errors.New("tabular needs a format header and formats"))
	}

	sources := []string{r.Template, r.Notes}
	if r.Table != nil {
		if len(r.Table.Columns) == 0 {
			errs = append(errs, errors.New("a table needs columns"))
		}

		sources = append(sources, r.Table.Header, r.Table.Footer, r.Table.Empty)
		for _, c := range r.Table.Columns {
			sources = append(sources, c.Value)
		}
	}

	for _, src := range sources {
		if _, err := compileTemplate(src); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// Answer is an operation's answer as the server sent it.
type Answer struct {
	ContentType string
	Header      http.Header
	Body        []byte
}

// Output is where and how an answer prints. Terminal says Stdout is a
// terminal, where raw bytes are cleaned of control characters and binary
// answers are refused.
type Output struct {
	Stdout   io.Writer
	Stderr   io.Writer
	JSON     bool
	Terminal bool
	Options  map[string]any
}

func isJSONType(contentType string) bool {
	mediaType, _, _ := mime.ParseMediaType(contentType)

	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func isNDJSONType(contentType string) bool {
	mediaType, _, _ := mime.ParseMediaType(contentType)

	return mediaType == "application/x-ndjson" || mediaType == "application/jsonl" || mediaType == "application/json-seq"
}

// Print prints answer as r says. Its errors carry no control characters,
// since they may quote the answer or the catalog.
func (r Render) Print(answer Answer, out Output) error {
	err := r.print(answer, out)

	var missing *requiredError
	if errors.As(err, &missing) {
		return missing
	}

	if err != nil {
		return errors.New(sanitizeText(err.Error()))
	}

	return nil
}

func (r Render) print(answer Answer, out Output) error {
	b := newBudget()
	jsonAnswer := isJSONType(answer.ContentType)

	switch {
	case r.Kind == RenderRows || (r.Kind == RenderMedia && out.JSON):
		return r.printRows(answer, out)
	case !jsonAnswer && out.JSON:
		return printTextAsJSON(out, answer)
	case r.Kind == RenderMedia, !jsonAnswer:
		return writeRaw(out, answer)
	case out.JSON || r.Kind == RenderJSON:
		return printIndented(out, answer.Body)
	}

	data, err := Decode(answer.Body)
	if err != nil {
		return fmt.Errorf("the answer is not valid JSON: %w", err)
	}

	if r.Notes != "" {
		notes, err := runTemplate(r.Notes, data, out.Options, b)
		if err != nil {
			return fmt.Errorf("rendering the notes: %w", err)
		}

		if _, err := io.WriteString(out.Stderr, sanitizeText(notes)); err != nil {
			return err
		}
	}

	var rendered string
	if r.Kind == RenderTable {
		rendered, err = r.Table.render(data, out.Options, b)
	} else {
		rendered, err = runTemplate(r.Template, data, out.Options, b)
	}

	if errors.Is(err, errNoRows) {
		return printIndented(out, answer.Body)
	}

	if err != nil {
		return fmt.Errorf("rendering the answer: %w", err)
	}

	return writeAligned(out.Stdout, rendered)
}

func contentTypeName(contentType string) string {
	if contentType == "" {
		return "untyped bytes"
	}

	return sanitizeValue(contentType)
}

func writeAligned(w io.Writer, rendered string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := io.WriteString(tw, sanitizeText(rendered)); err != nil {
		return err
	}

	return tw.Flush()
}

func printIndented(out Output, body []byte) error {
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(body), "", "  "); err != nil {
		return writeRaw(out, Answer{ContentType: "text/plain", Body: body})
	}

	buf.WriteByte('\n')

	return writeRaw(out, Answer{ContentType: "application/json", Body: buf.Bytes()})
}

func writeRaw(out Output, answer Answer) error {
	if !out.Terminal {
		_, err := out.Stdout.Write(answer.Body)

		return err
	}

	if !utf8.Valid(answer.Body) || bytes.IndexByte(answer.Body, 0) >= 0 {
		return fmt.Errorf("the answer is %d bytes of binary %s, which panda does not print to a terminal; redirect it to a file",
			len(answer.Body), contentTypeName(answer.ContentType))
	}

	_, err := io.WriteString(out.Stdout, sanitizeText(string(answer.Body)))

	return err
}

func (r Render) printRows(answer Answer, out Output) error {
	var format string
	if r.Tabular != nil {
		format = answer.Header.Get(r.Tabular.FormatHeader)
	}

	switch {
	case isJSONType(answer.ContentType) || isNDJSONType(answer.ContentType):
		return writeRaw(out, answer)
	case r.Tabular == nil && out.JSON:
		return printTextAsJSON(out, answer)
	case r.Tabular == nil:
		return writeRaw(out, answer)
	case format == "":
		return fmt.Errorf("the server did not say which format the answer is in (%s), so it cannot be read as columns and rows; upgrade the panda server",
			r.Tabular.FormatHeader)
	case slices.Contains(r.Tabular.Formats, format):
		columns, rows := ParseTabSeparated(answer.Body)

		data, err := json.Marshal(map[string]any{"columns": columns, "rows": rows})
		if err != nil {
			return err
		}

		return printIndented(out, data)
	case out.JSON:
		return fmt.Errorf("the answer is in %s, which is not JSON; drop -o json, or ask for JSON", sanitizeValue(format))
	default:
		return writeRaw(out, answer)
	}
}

func printTextAsJSON(out Output, answer Answer) error {
	if !utf8.Valid(answer.Body) {
		return fmt.Errorf("the answer is binary %s, not JSON; drop -o json and redirect it to a file", contentTypeName(answer.ContentType))
	}

	if len(bytes.TrimSpace(answer.Body)) == 0 {
		return nil
	}

	if json.Valid(answer.Body) {
		return printIndented(out, answer.Body)
	}

	data, err := json.Marshal(map[string]string{"mime_type": answer.ContentType, "content": string(answer.Body)})
	if err != nil {
		return err
	}

	return printIndented(out, data)
}

// ParseTabSeparated reads tab-separated rows with a header line, unescaping
// fields and reading \N as null.
func ParseTabSeparated(data []byte) ([]any, [][]any) {
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if lines[0] == "" {
		return []any{}, [][]any{}
	}

	rows := make([][]any, 0, len(lines)-1)
	for _, line := range lines[1:] {
		rows = append(rows, unescapeFields(line))
	}

	return unescapeFields(lines[0]), rows
}

var tabSeparatedEscapes = strings.NewReplacer(
	`\\`, `\`, `\t`, "\t", `\n`, "\n", `\r`, "\r", `\0`, "\x00", `\b`, "\b", `\f`, "\f", `\'`, "'",
)

func unescapeFields(line string) []any {
	fields := strings.Split(line, "\t")
	values := make([]any, len(fields))

	for i, field := range fields {
		if field != `\N` {
			values[i] = tabSeparatedEscapes.Replace(field)
		}
	}

	return values
}

var errNoRows = errors.New("the answer has no list of rows")

func (t *Table) items(data any) ([]any, error) {
	rows, found := lookup(data, t.Rows)
	if !found {
		return nil, errNoRows
	}

	items, err := list(rows)
	if err != nil {
		return nil, errNoRows
	}

	return items, nil
}

func (t *Table) render(data any, options map[string]any, b *budget) (string, error) {
	items, err := t.items(data)
	if err != nil {
		return "", err
	}

	var out strings.Builder

	if len(items) == 0 && t.Empty != "" {
		empty, err := runTemplate(t.Empty, data, options, b)
		if err != nil {
			return "", err
		}

		return strings.TrimSuffix(empty, "\n") + "\n", nil
	}

	if t.Header != "" {
		header, err := runTemplate(t.Header, data, options, b)
		if err != nil {
			return "", err
		}

		out.WriteString(header)
	}

	headers := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		headers[i] = cell(c.Header)
	}

	out.WriteString(strings.Join(headers, "\t") + "\n")

	compiled := make([]*template.Template, len(t.Columns))

	for i, c := range t.Columns {
		compiled[i], err = compileTemplateWith(c.Value, options, b)
		if err != nil {
			return "", err
		}
	}

	for _, item := range items {
		values := make([]string, len(compiled))

		for i, tmpl := range compiled {
			v, err := execute(tmpl, item, b)
			if err != nil {
				return "", err
			}

			values[i] = cell(v)
		}

		out.WriteString(strings.Join(values, "\t") + "\n")
	}

	if t.Footer != "" {
		footer, err := runTemplate(t.Footer, data, options, b)
		if err != nil {
			return "", err
		}

		out.WriteString(footer)
	}

	return out.String(), nil
}

func cell(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func lookup(data any, path string) (any, bool) {
	if path == "" {
		return data, true
	}

	for _, key := range strings.Split(path, ".") {
		m, ok := data.(map[string]any)
		if !ok {
			return nil, false
		}

		if data, ok = m[key]; !ok {
			return nil, false
		}
	}

	return data, true
}

// Decode reads a JSON answer into the values templates see: objects,
// lists, strings, booleans, nil, and numbers as int64, uint64 or float64.
func Decode(body []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()

	var v any
	if err := decoder.Decode(&v); err != nil {
		return nil, err
	}

	return plain(v), nil
}

func plain(v any) any {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}

		if n, err := strconv.ParseUint(v.String(), 10, 64); err == nil {
			return n
		}

		f, _ := v.Float64()

		return f
	case []any:
		for i := range v {
			v[i] = plain(v[i])
		}

		return v
	case map[string]any:
		for k := range v {
			v[k] = plain(v[k])
		}

		return v
	default:
		return v
	}
}

var bidiControls = []rune{'\u200e', '\u200f', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069'}

func dropped(r rune) bool {
	return unicode.IsControl(r) || slices.Contains(bidiControls, r) || r == utf8.RuneError
}

func sanitizeText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}

		if dropped(r) {
			return -1
		}

		return r
	}, s)
}

func sanitizeValue(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case dropped(r):
			return -1
		default:
			return r
		}
	}, s)
}

// Sanitize removes the control characters a terminal would act on from a
// server-provided string, keeping newlines and tabs.
func Sanitize(s string) string {
	return sanitizeText(s)
}
