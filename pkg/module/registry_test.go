package module

import (
	"context"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/types"
)

type baseTestExtension struct {
	name string
}

func (e *baseTestExtension) Name() string                  { return e.name }
func (e *baseTestExtension) Init(_ []byte) error           { return nil }
func (e *baseTestExtension) ApplyDefaults()                {}
func (e *baseTestExtension) Validate() error               { return nil }
func (e *baseTestExtension) Start(_ context.Context) error { return nil }
func (e *baseTestExtension) Stop(_ context.Context) error  { return nil }

type examplesTestExtension struct {
	baseTestExtension
	examples map[string]types.ExampleCategory
}

func (e *examplesTestExtension) Examples() map[string]types.ExampleCategory {
	return e.examples
}

func TestRegistryCapabilityAggregation(t *testing.T) {
	t.Parallel()

	reg := NewRegistry(logrus.New())

	reg.Add(&baseTestExtension{name: "base"})
	reg.Add(&examplesTestExtension{
		baseTestExtension: baseTestExtension{name: "examples"},
		examples: map[string]types.ExampleCategory{
			"queries": {Name: "Queries"},
		},
	})

	for _, name := range reg.All() {
		if err := reg.InitModule(name, nil); err != nil {
			t.Fatalf("InitModule(%q) error = %v", name, err)
		}
	}

	examples := reg.Examples()
	if _, ok := examples["queries"]; !ok || len(examples) != 1 {
		t.Fatalf("Examples() = %#v, want single capability contribution", examples)
	}
}
