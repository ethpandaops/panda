package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Effect says whether running an operation changes anything outside panda.
type Effect int

const (
	Read Effect = iota + 1
	Trigger
)

// RequirementKind names what a caller must hold to run an operation.
type RequirementKind int

const (
	RequiresNothing RequirementKind = iota
	RequiresDatasource
	RequiresNodes
	RequiresWorkflow
	RequiresFeature
)

// Requirement is what a caller must hold to run an operation: nothing, a
// datasource of type Name, Ethereum node reads, a workflow, or the feature Name.
type Requirement struct {
	Kind RequirementKind
	Name string
}

var (
	NeedsNothing  = Requirement{Kind: RequiresNothing}
	NeedsNodes    = Requirement{Kind: RequiresNodes}
	NeedsWorkflow = Requirement{Kind: RequiresWorkflow}
)

func NeedsDatasource(datasourceType string) Requirement {
	return Requirement{Kind: RequiresDatasource, Name: datasourceType}
}

func NeedsFeature(feature string) Requirement {
	return Requirement{Kind: RequiresFeature, Name: feature}
}

// Definition describes an operation independently of its argument and result
// types. Agent decides whether search offers it to agents, Operator whether
// only the trusted operator may run it; both are independent of Effect.
type Definition struct {
	ID       string
	Summary  string
	Effect   Effect
	Needs    Requirement
	Agent    bool
	Operator bool
}

// Operation is a Definition with its argument type A and result type R.
type Operation[A, R any] struct{ Definition }

var declared []Declaration

// Declaration is an operation with its arguments, the item type of each array
// argument, and whether it answers with Media instead of JSON.
type Declaration struct {
	Definition

	Args  []Arg
	Items map[string]string
	Media bool
}

// Declare returns the declaration of op, read from its argument and result
// types.
func Declare[A, R any](op *Operation[A, R]) Declaration {
	args, _, _ := argsOf(reflect.TypeFor[A]())

	return Declaration{
		Definition: op.Definition,
		Args:       args,
		Items:      itemsOf(reflect.TypeFor[A]()),
		Media:      reflect.TypeFor[R]() == reflect.TypeFor[Media](),
	}
}

// New declares an operation. Declared operations are what Declared returns,
// and a registry refuses to start unless each one is bound exactly once.
func New[A, R any](d Definition) *Operation[A, R] {
	op := &Operation[A, R]{Definition: d}
	declared = append(declared, Declare(op))

	return op
}

// Declared returns every operation declared with New, sorted by id.
func Declared() []Definition {
	defs := make([]Definition, len(declared))
	for i, d := range declared {
		defs[i] = d.Definition
	}

	return sortedDefinitions(defs)
}

// Declarations returns every operation declared with New with its schema,
// sorted by id.
func Declarations() []Declaration {
	sorted := slices.Clone(declared)
	slices.SortFunc(sorted, func(a, b Declaration) int { return strings.Compare(a.ID, b.ID) })

	return sorted
}

// Body is an operation request exactly as the caller sent it, JSON of the form
// {"args": {...}}.
type Body []byte

// Media is a result that carries bytes in the content type the upstream used.
// Status is the HTTP status the result is served with; zero means 200. Header
// holds the other response headers the operation sets, such as Cache-Control,
// which HTTP transports write with the result.
type Media struct {
	Status      int
	ContentType string
	Header      http.Header
	Body        io.Reader
}

// Error is a failed operation as transports return it: an HTTP status and the
// body describing the failure. Header holds the other response headers the
// operation set, which HTTP transports write with the error.
type Error struct {
	Status      int
	ContentType string
	Header      http.Header
	Body        []byte
}

// NewError returns an operation failure with status and a JSON body that
// carries message.
func NewError(status int, message string) *Error {
	return &Error{Status: status, ContentType: "application/json", Body: errorBody(message)}
}

func (e *Error) Error() string {
	var message struct {
		Error string `json:"error"`
	}

	if json.Unmarshal(e.Body, &message) == nil && message.Error != "" {
		return message.Error
	}

	return strings.TrimSpace(string(e.Body))
}

var (
	ErrUnknownOperation  = errors.New("unknown operation")
	ErrInvalidDefinition = errors.New("invalid operation definition")
	ErrDuplicateBinding  = errors.New("operation bound more than once")
	ErrMissingBinding    = errors.New("operation not bound")
	ErrOrphanBinding     = errors.New("binding names no declared operation")
)

// Binding attaches an executor to an operation's definition.
type Binding struct {
	Definition

	declaration Declaration
	args        []Arg
	argsErr     error
	freeForm    []freeFormField
	resultFor   reflect.Type
	run         func(ctx context.Context, body Body) (Media, error)
}

// Bind attaches exec to op. The binding validates the request against the
// arguments of A, decodes A from it, and encodes R as JSON unless R is Media.
func Bind[A, R any](op *Operation[A, R], exec func(context.Context, A) (R, error)) Binding {
	args, patterns, argsErr := argsOf(reflect.TypeFor[A]())

	return Binding{
		Definition:  op.Definition,
		declaration: Declare(op),
		args:        args,
		argsErr:     argsErr,
		freeForm:    freeFormFields(reflect.TypeFor[A](), "", map[reflect.Type]bool{}),
		resultFor:   reflect.TypeFor[R](),
		run: func(ctx context.Context, body Body) (Media, error) {
			decoded, err := decodeArgs[A](args, patterns, body)
			if err != nil {
				return Media{}, err
			}

			result, err := exec(ctx, decoded)

			var unread *Unread
			if errors.As(err, &unread) {
				media, err := encodeResult(result)
				if media.Header == nil {
					media.Header = http.Header{}
				}

				media.Header.Set(NoteHeader, unread.Note)

				return media, err
			}

			if err != nil {
				return Media{}, err
			}

			return encodeResult(result)
		},
	}
}

func decodeArgs[A any](schema []Arg, patterns map[string]*regexp.Regexp, body Body) (A, error) {
	var args A

	var request struct {
		Args json.RawMessage `json:"args"`
	}

	if err := strictDecode(body, &request); err != nil {
		return args, NewError(http.StatusBadRequest, "invalid request body: "+err.Error())
	}

	if len(request.Args) == 0 || string(request.Args) == "null" {
		request.Args = json.RawMessage("{}")
	}

	var sent map[string]json.RawMessage
	if err := json.Unmarshal(request.Args, &sent); err != nil {
		return args, NewError(http.StatusBadRequest, "args must be an object")
	}

	if err := validate(schema, patterns, sent); err != nil {
		return args, err
	}

	if err := strictDecode(request.Args, &args); err != nil {
		return args, argumentError(schema, err)
	}

	return args, nil
}

func strictDecode(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()

	return decoder.Decode(v)
}

// Credential is a result that carries a credential, such as a bearer token.
// Transports tell caches not to store it.
type Credential interface{ Credential() }

func encodeResult[R any](result R) (Media, error) {
	if media, ok := any(result).(Media); ok {
		return media, nil
	}

	data, err := json.Marshal(result)
	if err != nil {
		return Media{}, fmt.Errorf("encoding result: %w", err)
	}

	media := Media{ContentType: "application/json", Body: bytes.NewReader(data)}
	if _, ok := any(result).(Credential); ok {
		media.Header = http.Header{"Cache-Control": []string{"no-store"}}
	}

	return media, nil
}

func errorBody(message string) []byte {
	data, _ := json.Marshal(map[string]string{"error": message})

	return append(data, '\n')
}

// Registry holds exactly one binding for each declared operation.
type Registry struct {
	bindings map[string]Binding
}

// NewRegistry checks that every declared operation is bound exactly once and
// that every binding names a declared operation with the same definition.
func NewRegistry(declared []Definition, bindings []Binding) (*Registry, error) {
	var errs []error

	defs := make(map[string]Definition, len(declared))

	for _, d := range declared {
		switch _, dup := defs[d.ID]; {
		case d.ID == "":
			errs = append(errs, fmt.Errorf("%w: no id", ErrInvalidDefinition))
		case dup:
			errs = append(errs, fmt.Errorf("%w: %s is declared more than once", ErrInvalidDefinition, d.ID))
		case d.Effect != Read && d.Effect != Trigger:
			errs = append(errs, fmt.Errorf("%w: %s declares no effect", ErrInvalidDefinition, d.ID))
		}

		defs[d.ID] = d
	}

	bound := make(map[string]Binding, len(bindings))

	for _, b := range bindings {
		def, ok := defs[b.ID]

		switch _, dup := bound[b.ID]; {
		case !ok:
			errs = append(errs, fmt.Errorf("%w: %s", ErrOrphanBinding, b.ID))
		case dup:
			errs = append(errs, fmt.Errorf("%w: %s", ErrDuplicateBinding, b.ID))
		case b.Definition != def:
			errs = append(errs, fmt.Errorf("%w: %s is bound with a different definition than the declared one", ErrOrphanBinding, b.ID))
		case b.run == nil:
			errs = append(errs, fmt.Errorf("%w: %s has no executor", ErrMissingBinding, b.ID))
		case b.argsErr != nil:
			errs = append(errs, fmt.Errorf("%w: %s: %w", ErrInvalidDefinition, b.ID, b.argsErr))
		}

		errs = append(errs, b.passthroughErrors()...)

		if untypedResult(b.resultFor) {
			errs = append(errs, fmt.Errorf("%w: %s returns %s, which holds any answer; give it a type, or return Media", ErrInvalidDefinition, b.ID, b.resultFor))
		}
		bound[b.ID] = b
	}

	for _, id := range slices.Sorted(maps.Keys(defs)) {
		if _, ok := bound[id]; !ok {
			errs = append(errs, fmt.Errorf("%w: %s", ErrMissingBinding, id))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return &Registry{bindings: bound}, nil
}

func (b Binding) passthroughErrors() []error {
	if b.resultFor == reflect.TypeFor[Media]() {
		return nil
	}

	errs := make([]error, 0, len(b.freeForm))

	for _, field := range b.freeForm {
		if needs, ok := fixedShapeLanguages[field.language]; ok && needs == b.Needs {
			continue
		}

		errs = append(errs, fmt.Errorf("%w: %s passes %s through to the upstream but returns %s; return Media, constrain it with an enum, or tag the expression language whose answers it cannot reshape on an operation that reads its datasource",
			ErrInvalidDefinition, b.ID, field.path, b.resultFor))
	}

	return errs
}

func untypedResult(t reflect.Type) bool {
	switch {
	case t == reflect.TypeFor[json.RawMessage](), t.Kind() == reflect.Interface:
		return true
	case t.Kind() == reflect.Slice:
		return t.Elem().Kind() == reflect.Uint8 || untypedResult(t.Elem())
	case t.Kind() == reflect.Map:
		return untypedResult(t.Elem())
	}

	return false
}

// Definitions returns every registered operation, sorted by id.
func (r *Registry) Definitions() []Definition {
	defs := make([]Definition, 0, len(r.bindings))
	for _, b := range r.bindings {
		defs = append(defs, b.Definition)
	}

	return sortedDefinitions(defs)
}

// Declarations returns every registered operation with its schema, sorted by
// id.
func (r *Registry) Declarations() []Declaration {
	decls := make([]Declaration, 0, len(r.bindings))
	for _, b := range r.bindings {
		decls = append(decls, b.declaration)
	}

	slices.SortFunc(decls, func(a, b Declaration) int { return strings.Compare(a.ID, b.ID) })

	return decls
}

// Definition returns the operation registered under id.
func (r *Registry) Definition(id string) (Definition, bool) {
	b, ok := r.bindings[id]

	return b.Definition, ok
}

// Execute runs the operation registered under id with the request body.
func (r *Registry) Execute(ctx context.Context, id string, body Body) (Media, error) {
	b, ok := r.bindings[id]
	if !ok {
		return Media{}, fmt.Errorf("%w %q", ErrUnknownOperation, id)
	}

	return b.run(ctx, body)
}

func sortedDefinitions(defs []Definition) []Definition {
	sorted := slices.Clone(defs)
	slices.SortFunc(sorted, func(a, b Definition) int { return strings.Compare(a.ID, b.ID) })

	return sorted
}
