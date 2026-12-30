package operations

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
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
	RequiresClusters
)

// Requirement is what a caller must hold to run an operation: nothing, a
// datasource of type Name, Ethereum node reads, a workflow, the feature Name, or
// cluster access. A caller without cluster access is told that an operation that
// needs it doesn't exist.
type Requirement struct {
	Kind RequirementKind
	Name string
}

var (
	NeedsNothing  = Requirement{Kind: RequiresNothing}
	NeedsNodes    = Requirement{Kind: RequiresNodes}
	NeedsWorkflow = Requirement{Kind: RequiresWorkflow}
	NeedsClusters = Requirement{Kind: RequiresClusters}
)

func NeedsDatasource(datasourceType string) Requirement {
	return Requirement{Kind: RequiresDatasource, Name: datasourceType}
}

func NeedsFeature(feature string) Requirement {
	return Requirement{Kind: RequiresFeature, Name: feature}
}

// Definition describes an operation to every surface. Agent decides whether
// search offers it to agents, Operator whether only the trusted operator may
// run it; both are independent of Effect. The CLI generates a command for every
// operation unless NoCommand says why it has none.
type Definition struct {
	ID        string
	Summary   string
	Effect    Effect
	Needs     Requirement
	Agent     bool
	Operator  bool
	NoCommand string
	Args      []Arg
	// Returns outlines the result. New derives it from the result type.
	Returns string

	result reflect.Type
}

// UpstreamAnswer is the Returns of an operation that passes on what an
// upstream service answered.
const UpstreamAnswer = "the upstream service's own answer, unchanged"

// Operation is a Definition with its argument type A and result type R. R is
// Media when the bytes are an upstream's answer, passed on unchanged, and a Go
// type only when panda creates the answer itself.
type Operation[A, R any] struct{ Definition }

var declared []Definition

// New declares an operation that the server must bind exactly once.
func New[A, R any](d Definition) *Operation[A, R] {
	d.Args = argsOf(reflect.TypeFor[A]())
	d.result = reflect.TypeFor[R]()

	if d.Returns == "" {
		d.Returns = UpstreamAnswer
		if d.result != reflect.TypeFor[Media]() {
			d.Returns = outlineType(d.result)
		}
	}

	declared = append(declared, d)

	return &Operation[A, R]{Definition: d}
}

// Declared returns every operation declared with New, in declaration order.
func Declared() []Definition {
	return slices.Clone(declared)
}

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

// JSON is a result that passes on JSON bytes unchanged.
func JSON(body []byte) Media {
	return Media{ContentType: "application/json", Body: bytes.NewReader(body)}
}

// Error is a failed operation as transports return it: an HTTP status and a
// message. Header holds the other response headers the operation set, which
// HTTP transports write with the error.
type Error struct {
	Status  int
	Message string
	Header  http.Header
}

func NewError(status int, message string) *Error {
	return &Error{Status: status, Message: message}
}

func (e *Error) Error() string { return e.Message }

var (
	ErrUnknownOperation  = errors.New("unknown operation")
	ErrInvalidDefinition = errors.New("invalid operation definition")
	ErrDuplicateBinding  = errors.New("operation bound more than once")
	ErrMissingBinding    = errors.New("operation not bound")
	ErrOrphanBinding     = errors.New("binding names no declared operation")
)

// Binding attaches an executor to an operation.
type Binding struct {
	id  string
	run func(ctx context.Context, args json.RawMessage) (Media, error)
}

// Bind attaches exec to op. The binding checks a request against the arguments
// of A, decodes A from it, and encodes R as JSON unless R is Media.
func Bind[A, R any](op *Operation[A, R], exec func(context.Context, A) (R, error)) Binding {
	return BindArgs(op.Definition, func(ctx context.Context, sent json.RawMessage) (Media, error) {
		var args A

		if err := decodeArgs(op.Args, sent, &args); err != nil {
			return Media{}, err
		}

		result, err := exec(ctx, args)
		if err != nil {
			return Media{}, err
		}

		return encodeResult(result)
	})
}

// BindArgs attaches exec to the operation d, which reads its own arguments
// from a JSON object.
func BindArgs(d Definition, exec func(ctx context.Context, args json.RawMessage) (Media, error)) Binding {
	return Binding{id: d.ID, run: exec}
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

	media := JSON(data)
	if _, ok := any(result).(Credential); ok {
		media.Header = http.Header{"Cache-Control": []string{"no-store"}}
	}

	return media, nil
}

// Registry holds exactly one binding for each declared operation.
type Registry struct {
	definitions []Definition
	byID        map[string]Definition
	run         map[string]func(ctx context.Context, args json.RawMessage) (Media, error)
}

// NewRegistry checks that every declared operation is bound exactly once and
// that every binding names a declared operation.
func NewRegistry(declared []Definition, bindings []Binding) (*Registry, error) {
	r := &Registry{
		definitions: declared,
		byID:        make(map[string]Definition, len(declared)),
		run:         make(map[string]func(context.Context, json.RawMessage) (Media, error), len(bindings)),
	}

	var errs []error

	for _, d := range declared {
		switch _, dup := r.byID[d.ID]; {
		case dup:
			errs = append(errs, fmt.Errorf("%w: %s is declared more than once", ErrInvalidDefinition, d.ID))
		case !strings.Contains(d.ID, "."), d.Summary == "", d.Effect != Read && d.Effect != Trigger:
			errs = append(errs, fmt.Errorf("%w: %q needs a group.name id, a summary and an effect", ErrInvalidDefinition, d.ID))
		}

		r.byID[d.ID] = d
	}

	for _, b := range bindings {
		_, known := r.byID[b.id]

		switch _, dup := r.run[b.id]; {
		case !known:
			errs = append(errs, fmt.Errorf("%w: %s", ErrOrphanBinding, b.id))
		case dup:
			errs = append(errs, fmt.Errorf("%w: %s", ErrDuplicateBinding, b.id))
		}

		r.run[b.id] = b.run
	}

	for _, d := range declared {
		if r.run[d.ID] == nil {
			errs = append(errs, fmt.Errorf("%w: %s", ErrMissingBinding, d.ID))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return r, nil
}

// Definitions returns every registered operation in declaration order.
func (r *Registry) Definitions() []Definition { return r.definitions }

// Definition returns the operation registered under id.
func (r *Registry) Definition(id string) (Definition, bool) {
	d, ok := r.byID[id]

	return d, ok
}

// Execute runs the operation registered under id with args, a JSON object.
// Empty or null args mean no arguments.
func (r *Registry) Execute(ctx context.Context, id string, args json.RawMessage) (Media, error) {
	run, ok := r.run[id]
	if !ok {
		return Media{}, fmt.Errorf("%w %q", ErrUnknownOperation, id)
	}

	if string(args) == "null" {
		args = nil
	}

	return run(ctx, json.RawMessage(cmp.Or(string(args), "{}")))
}
