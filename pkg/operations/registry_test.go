package operations_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ethpandaops/panda/pkg/operations"
)

type greetArgs struct {
	Name  string `json:"name"`
	Times int64  `json:"times"`
}

type greeting struct {
	Text string `json:"text"`
}

type echoArgs struct {
	Text string `json:"text"`
}

var (
	greet = &operations.Operation[greetArgs, greeting]{Definition: operations.Definition{ID: "test.greet", Summary: "Greet", Effect: operations.Read}}
	raw   = &operations.Operation[echoArgs, operations.Media]{Definition: operations.Definition{ID: "test.raw", Summary: "Echo", Effect: operations.Trigger}}
)

func greetBinding() operations.Binding {
	return operations.Bind(greet, func(_ context.Context, a greetArgs) (greeting, error) {
		return greeting{Text: strings.Repeat("hi "+a.Name+" ", int(a.Times))}, nil
	})
}

func rawBinding() operations.Binding {
	return operations.Bind(raw, func(_ context.Context, a echoArgs) (operations.Media, error) {
		return operations.Media{Status: http.StatusAccepted, ContentType: "application/octet-stream", Body: strings.NewReader(a.Text)}, nil
	})
}

func declaredTestOperations() []operations.Definition {
	return []operations.Definition{greet.Definition, raw.Definition}
}

func readAll(t *testing.T, media operations.Media) string {
	t.Helper()

	data, err := io.ReadAll(media.Body)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestRegistryRunsEachOperationThroughItsBinding(t *testing.T) {
	t.Parallel()

	registry, err := operations.NewRegistry(declaredTestOperations(), []operations.Binding{greetBinding(), rawBinding()})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	media, err := registry.Execute(context.Background(), "test.greet", operations.Body(`{"args":{"name":"ana","times":2}}`))
	if err != nil {
		t.Fatalf("greet: %v", err)
	}

	if got := readAll(t, media); media.ContentType != "application/json" || got != `{"text":"hi ana hi ana "}` {
		t.Fatalf("greet = %s %q, want the typed result as JSON", media.ContentType, got)
	}

	media, err = registry.Execute(context.Background(), "test.raw", operations.Body(`{"args":{"text":"\u0000bytes"}}`))
	if err != nil {
		t.Fatalf("raw: %v", err)
	}

	if got := readAll(t, media); media.Status != http.StatusAccepted || media.ContentType != "application/octet-stream" || got != "\x00bytes" {
		t.Fatalf("raw = %d %s %q, want the Media the executor returned", media.Status, media.ContentType, got)
	}

	if ids := registry.Definitions(); len(ids) != 2 || ids[0].ID != "test.greet" || ids[1].ID != "test.raw" {
		t.Fatalf("Definitions = %v, want both operations sorted by id", ids)
	}
}

func TestRegistryRefusesArgumentsTheOperationDoesNotDeclare(t *testing.T) {
	t.Parallel()

	registry, err := operations.NewRegistry(declaredTestOperations(), []operations.Binding{greetBinding(), rawBinding()})
	if err != nil {
		t.Fatal(err)
	}

	for _, body := range []string{`{"args":{"name":"ana","sql":"DROP"}}`, `{"args":{"times":"2"}}`, `not json`} {
		_, err := registry.Execute(context.Background(), "test.greet", operations.Body(body))

		var failed *operations.Error
		if !errors.As(err, &failed) || failed.Status != http.StatusBadRequest {
			t.Errorf("greet %s = %v, want a 400 operation error", body, err)
		}
	}

	if _, err := registry.Execute(context.Background(), "test.missing", operations.Body(`{}`)); !errors.Is(err, operations.ErrUnknownOperation) {
		t.Fatalf("unknown id = %v, want ErrUnknownOperation", err)
	}
}

func TestRegistryRefusesToStartUnlessEveryOperationIsBoundExactlyOnce(t *testing.T) {
	t.Parallel()

	stray := &operations.Operation[echoArgs, operations.Media]{Definition: operations.Definition{ID: "test.stray", Effect: operations.Read}}
	renamed := &operations.Operation[echoArgs, operations.Media]{Definition: raw.Definition}
	renamed.Summary = "Something else"

	untyped := &operations.Operation[operations.Body, operations.Media]{Definition: operations.Definition{ID: "test.untyped", Summary: "Relay", Effect: operations.Trigger}}
	untypedBinding := operations.Bind(untyped, func(_ context.Context, body operations.Body) (operations.Media, error) {
		return operations.Media{Body: strings.NewReader(string(body))}, nil
	})

	noEffect := operations.Definition{ID: "test.no_effect"}

	cases := []struct {
		name     string
		declared []operations.Definition
		bindings []operations.Binding
		want     error
	}{
		{"missing", declaredTestOperations(), []operations.Binding{greetBinding()}, operations.ErrMissingBinding},
		{"duplicate", declaredTestOperations(), []operations.Binding{greetBinding(), rawBinding(), greetBinding()}, operations.ErrDuplicateBinding},
		{"orphan", declaredTestOperations(), []operations.Binding{greetBinding(), rawBinding(), operations.Bind(stray, nil)}, operations.ErrOrphanBinding},
		{"different definition", declaredTestOperations(), []operations.Binding{greetBinding(), operations.Bind(renamed, nil)}, operations.ErrOrphanBinding},
		{"declared twice", append(declaredTestOperations(), greet.Definition), []operations.Binding{greetBinding(), rawBinding()}, operations.ErrInvalidDefinition},
		{"no effect", append(declaredTestOperations(), noEffect), []operations.Binding{greetBinding(), rawBinding()}, operations.ErrInvalidDefinition},
		{"untyped arguments", append(declaredTestOperations(), untyped.Definition), []operations.Binding{greetBinding(), rawBinding(), untypedBinding}, operations.ErrInvalidDefinition},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			registry, err := operations.NewRegistry(tc.declared, tc.bindings)
			if !errors.Is(err, tc.want) || registry != nil {
				t.Fatalf("NewRegistry = %v, %v; want %v", registry, err, tc.want)
			}
		})
	}
}

func TestDeclaredOperationsAreCompleteDefinitions(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}

	for _, def := range operations.Declared() {
		if def.ID == "" || def.Summary == "" || (def.Effect != operations.Read && def.Effect != operations.Trigger) {
			t.Errorf("incomplete definition %+v", def)
		}

		if seen[def.ID] {
			t.Errorf("%s is declared twice", def.ID)
		}

		seen[def.ID] = true

		if def.Agent && def.Operator {
			t.Errorf("%s is offered to agents but only the operator may run it", def.ID)
		}
	}
}
