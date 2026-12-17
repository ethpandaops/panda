package operations_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ethpandaops/panda/pkg/operations"
)

type validatorArgs struct {
	Network string `json:"network" required:"true" description:"Network name"`
	Index   string `json:"index" required:"true" pattern:"^[0-9]+$"`
	Order   string `json:"order,omitempty" enum:"asc,desc"`
	Slot    uint64 `json:"slot,omitempty"`
}

var lookup = &operations.Operation[validatorArgs, greeting]{Definition: operations.Definition{ID: "test.lookup", Summary: "Look up", Effect: operations.Read}}

func lookupRegistry(t *testing.T) *operations.Registry {
	t.Helper()

	binding := operations.Bind(lookup, func(_ context.Context, a validatorArgs) (greeting, error) {
		return greeting{Text: a.Network + "/" + a.Index + "/" + a.Order}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{lookup.Definition}, []operations.Binding{binding})
	if err != nil {
		t.Fatal(err)
	}

	return registry
}

func TestArgsComeFromTheArgumentStruct(t *testing.T) {
	t.Parallel()

	want := []operations.Arg{
		{Name: "network", Type: "string", Required: true, Description: "Network name"},
		{Name: "index", Type: "string", Required: true, Pattern: "^[0-9]+$"},
		{Name: "order", Type: "string", Enum: []string{"asc", "desc"}},
		{Name: "slot", Type: "integer"},
	}

	if got := lookup.Args(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Args = %+v, want %+v", got, want)
	}
}

func TestBindValidatesArgumentsBeforeTheExecutorRuns(t *testing.T) {
	t.Parallel()

	registry := lookupRegistry(t)

	refusedArgument := map[string]string{
		`{"args":{"index":"1"}}`:                                   "network",
		`{"args":{"network":null,"index":"1"}}`:                    "network",
		`{"args":{"network":"","index":"1"}}`:                      "network",
		`{"args":{"network":1,"index":"1"}}`:                       "network",
		`{"args":{"network":"hoodi","index":"0x1"}}`:               "index",
		`{"args":{"network":"hoodi","index":"1","order":"up"}}`:    "order",
		`{"args":{"network":"hoodi","index":"1","slot":-1}}`:       "slot",
		`{"args":{"network":"hoodi","index":"1","slot":"2"}}`:      "slot",
		`{"args":{"network":"hoodi","index":"1","extra":true}}`:    "extra",
		`{"args":["hoodi"]}`:                                       "args",
		`{"args":{"network":"hoodi","index":"1"},"other":"field"}`: "other",
	}

	for body, argument := range refusedArgument {
		_, err := registry.Execute(context.Background(), lookup.ID, operations.Body(body))

		var failed *operations.Error
		if !errors.As(err, &failed) || failed.Status != http.StatusBadRequest || !strings.Contains(failed.Error(), argument) {
			t.Errorf("%s = %v, want a 400 naming %s", body, err, argument)
		}
	}

	_, err := registry.Execute(context.Background(), lookup.ID, operations.Body(`{"args":{"network":"hoodi","index":"1","limit":5}}`))
	for _, arg := range lookup.Args() {
		if err == nil || !strings.Contains(err.Error(), arg.Name) {
			t.Errorf("refusing an unknown argument = %v, want it to name the argument %s", err, arg.Name)
		}
	}

	media, err := registry.Execute(context.Background(), lookup.ID, operations.Body(`{"args":{"network":"hoodi","index":"7","order":"desc","slot":18446744073709551615}}`))
	if err != nil {
		t.Fatal(err)
	}

	if got := readAll(t, media); got != `{"text":"hoodi/7/desc"}` {
		t.Fatalf("valid arguments ran the executor with %s", got)
	}
}

type requiredSlotArgs struct {
	Slot uint64 `json:"slot" required:"true"`
}

func TestBindRefusesNullForARequiredArgumentOfAnyType(t *testing.T) {
	t.Parallel()

	ran := false
	op := &operations.Operation[requiredSlotArgs, greeting]{Definition: operations.Definition{ID: "test.slot", Summary: "Slot", Effect: operations.Read}}
	binding := operations.Bind(op, func(context.Context, requiredSlotArgs) (greeting, error) {
		ran = true

		return greeting{}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
	if err != nil {
		t.Fatal(err)
	}

	for _, body := range []string{`{"args":{"slot":null}}`, `{"args":{}}`} {
		_, err := registry.Execute(context.Background(), op.ID, operations.Body(body))

		var failed *operations.Error
		if !errors.As(err, &failed) || failed.Status != http.StatusBadRequest {
			t.Errorf("%s = %v, want a 400", body, err)
		}
	}

	if ran {
		t.Fatal("the executor ran without its required slot")
	}

	if _, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"slot":0}}`)); err != nil || !ran {
		t.Fatalf("slot 0 = %v, want it to run", err)
	}
}

type sqlArgs struct {
	SQL string `json:"sql" required:"true"`
}

type renamedSQLArgs struct {
	Statement string `json:"statement" passthrough:"sql"`
}

type pathArgs struct {
	Path string `json:"path"`
}

type narrowedPathArgs struct {
	Path string `json:"path" enum:"/eth/v1/node/version,/eth/v1/node/health"`
}

type rpcArgs struct {
	Method string `json:"method"`
}

type acceptArgs struct {
	Accept string `json:"accept"`
}

type upperSQLArgs struct {
	SQL string `json:"SQL"`
}

type endpointArgs struct {
	Endpoint string `json:"endpoint"`
}

type urlArgs struct {
	URL string `json:"url"`
}

type queryArgs struct {
	Query string `json:"query"`
}

type promQLArgs struct {
	Query string `json:"query" expression:"promql"`
}

type unlistedExpressionArgs struct {
	Query string `json:"query" expression:"sql"`
}

type passthroughExpressionArgs struct {
	Statement string `json:"statement" expression:"promql" passthrough:"sql"`
}

type apiPathArgs struct {
	APIPath string `json:"api_path"`
}

type camelURLArgs struct {
	CallbackURL string `json:"callbackUrl"`
}

type formatArgs struct {
	Format string `json:"format"`
}

type nestedSQLArgs struct {
	Filter struct {
		SQL string `json:"sql"`
	} `json:"filter"`
}

type sliceOfPathsArgs struct {
	Steps []struct {
		Path string `json:"path"`
	} `json:"steps"`
}

func bindingReturning[A, R any](id string) (operations.Definition, operations.Binding) {
	return bindingNeeding[A, R](id, operations.Requirement{})
}

func bindingNeeding[A, R any](id string, needs operations.Requirement) (operations.Definition, operations.Binding) {
	op := &operations.Operation[A, R]{Definition: operations.Definition{ID: id, Summary: id, Effect: operations.Read, Needs: needs}}

	return op.Definition, operations.Bind(op, func(context.Context, A) (R, error) {
		var r R

		return r, nil
	})
}

func TestTypedOperationsCannotPassFreeFormArgumentsThrough(t *testing.T) {
	t.Parallel()

	refused := map[string]func(string) (operations.Definition, operations.Binding){
		"test.sql":                    bindingReturning[sqlArgs, greeting],
		"test.statement":              bindingReturning[renamedSQLArgs, greeting],
		"test.path":                   bindingReturning[pathArgs, map[string]any],
		"test.rpc":                    bindingReturning[rpcArgs, []string],
		"test.accept":                 bindingReturning[acceptArgs, greeting],
		"test.upper":                  bindingReturning[upperSQLArgs, greeting],
		"test.endpoint":               bindingReturning[endpointArgs, greeting],
		"test.url":                    bindingReturning[urlArgs, greeting],
		"test.query":                  bindingReturning[queryArgs, greeting],
		"test.api_path":               bindingReturning[apiPathArgs, greeting],
		"test.callback":               bindingReturning[camelURLArgs, greeting],
		"test.format":                 bindingReturning[formatArgs, greeting],
		"test.nested":                 bindingReturning[nestedSQLArgs, greeting],
		"test.steps":                  bindingReturning[sliceOfPathsArgs, greeting],
		"test.sql_expression":         bindingReturning[unlistedExpressionArgs, greeting],
		"test.passthrough_expression": bindingReturning[passthroughExpressionArgs, greeting],
		"test.promql":                 bindingReturning[promQLArgs, greeting],
		"test.promql_clickhouse": func(id string) (operations.Definition, operations.Binding) {
			return bindingNeeding[promQLArgs, greeting](id, operations.NeedsDatasource("clickhouse"))
		},
	}

	for name, build := range refused {
		def, binding := build(name)

		registry, err := operations.NewRegistry([]operations.Definition{def}, []operations.Binding{binding})
		if !errors.Is(err, operations.ErrInvalidDefinition) || registry != nil {
			t.Errorf("%s: NewRegistry = %v, want it refused for passing a free-form argument into a fixed result", name, err)
		}
	}

	allowed := map[string]func() (operations.Definition, operations.Binding){
		"media": func() (operations.Definition, operations.Binding) {
			return bindingReturning[sqlArgs, operations.Media]("test.sql")
		},
		"enum": func() (operations.Definition, operations.Binding) {
			return bindingReturning[narrowedPathArgs, greeting]("test.path")
		},
		"promql": func() (operations.Definition, operations.Binding) {
			return bindingNeeding[promQLArgs, greeting]("test.promql", operations.NeedsDatasource("prometheus"))
		},
		"untyped":  func() (operations.Definition, operations.Binding) { return raw.Definition, rawBinding() },
		"no paths": func() (operations.Definition, operations.Binding) { return greet.Definition, greetBinding() },
	}

	for name, build := range allowed {
		def, binding := build()

		if _, err := operations.NewRegistry([]operations.Definition{def}, []operations.Binding{binding}); err != nil {
			t.Errorf("%s: NewRegistry = %v, want it accepted", name, err)
		}
	}
}

type badPatternArgs struct {
	Index string `json:"index" pattern:"["`
}

type intEnumArgs struct {
	Count int `json:"count" enum:"1,2"`
}

type fieldsOfAnyShape struct {
	Name  string                     `json:"name"`
	Extra map[string]json.RawMessage `json:"extra"`
}

func TestTypedOperationsReturnATypedResultOrMedia(t *testing.T) {
	t.Parallel()

	for name, build := range map[string]func() (operations.Definition, operations.Binding){
		"json.RawMessage": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, json.RawMessage]("test.raw")
		},
		"map[string]any": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, map[string]any]("test.map")
		},
		"any": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, any]("test.any")
		},
		"[]byte": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, []byte]("test.bytes")
		},
		"[]any": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, []any]("test.list")
		},
		"map[string]json.RawMessage": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, map[string]json.RawMessage]("test.raws")
		},
	} {
		def, binding := build()

		if _, err := operations.NewRegistry([]operations.Definition{def}, []operations.Binding{binding}); !errors.Is(err, operations.ErrInvalidDefinition) {
			t.Errorf("%s: NewRegistry = %v, want ErrInvalidDefinition", name, err)
		}
	}

	for name, build := range map[string]func() (operations.Definition, operations.Binding){
		"struct with a field of any shape": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, fieldsOfAnyShape]("test.struct")
		},
		"[]string": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, []string]("test.strings")
		},
		"int64": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, int64]("test.id")
		},
		"operations.Media": func() (operations.Definition, operations.Binding) {
			return bindingReturning[greetArgs, operations.Media]("test.media")
		},
	} {
		def, binding := build()

		if _, err := operations.NewRegistry([]operations.Definition{def}, []operations.Binding{binding}); err != nil {
			t.Errorf("%s: NewRegistry = %v, want it accepted", name, err)
		}
	}
}

func TestRegistryRefusesArgumentTagsItCannotEnforce(t *testing.T) {
	t.Parallel()

	for name, build := range map[string]func(string) (operations.Definition, operations.Binding){
		"test.pattern": bindingReturning[badPatternArgs, greeting],
		"test.enum":    bindingReturning[intEnumArgs, greeting],
		"test.slice":   bindingReturning[[]string, greeting],
	} {
		def, binding := build(name)

		if _, err := operations.NewRegistry([]operations.Definition{def}, []operations.Binding{binding}); !errors.Is(err, operations.ErrInvalidDefinition) {
			t.Errorf("%s: NewRegistry = %v, want ErrInvalidDefinition", name, err)
		}
	}
}

func TestBindRefusesKeysThatOnlyFoldToAnArgumentName(t *testing.T) {
	t.Parallel()

	registry := lookupRegistry(t)

	for _, body := range []string{
		`{"args":{"network":"hoodi","index":"1","Network":"../../x"}}`,
		`{"args":{"network":"hoodi","index":"1","networ\u212a":"../../x"}}`,
		`{"args":{"network":"hoodi","index":"1","inde\u017f":"0x1"}}`,
		`{"args":{"Network":"hoodi","index":"1"}}`,
	} {
		_, err := registry.Execute(context.Background(), lookup.ID, operations.Body(body))

		var failed *operations.Error
		if !errors.As(err, &failed) || failed.Status != http.StatusBadRequest {
			t.Errorf("%s = %v, want 400", body, err)
		}
	}

	media, err := registry.Execute(context.Background(), lookup.ID, operations.Body(`{"args":{"network":"hoodi","index":"1"}}`))
	if err != nil {
		t.Fatal(err)
	}

	if got := readAll(t, media); got != `{"text":"hoodi/1/"}` {
		t.Fatalf("the control ran with %s", got)
	}
}
