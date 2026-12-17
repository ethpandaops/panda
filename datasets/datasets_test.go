package datasets

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

func newLoaded(t *testing.T) *Module {
	t.Helper()

	m := New()
	if err := m.Init(nil); err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	return m
}

func newWithDatasources(t *testing.T, datasources ...types.DatasourceInfo) *Module {
	t.Helper()

	m := newLoaded(t)
	m.SetCaller(module.Caller{
		Datasources: func(context.Context) ([]types.DatasourceInfo, error) { return datasources, nil },
	})

	return m
}

func listDatasets(t *testing.T, m *Module, ctx context.Context) map[string]datasetSummary {
	t.Helper()

	out, err := m.handleDatasetsList(ctx, "datasets://list")
	if err != nil {
		t.Fatalf("handleDatasetsList() error = %v", err)
	}

	var parsed struct {
		Datasets []datasetSummary `json:"datasets"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("parsing datasets list: %v", err)
	}

	byName := make(map[string]datasetSummary, len(parsed.Datasets))
	for _, d := range parsed.Datasets {
		byName[d.Name] = d
	}

	return byName
}

func TestResourcesScopeToDeclaredDatasets(t *testing.T) {
	m := newWithDatasources(t, types.DatasourceInfo{
		Type: "clickhouse",
		Name: "clickhouse-raw",
		Contents: []types.DatasetBinding{
			{Dataset: "otel-logs", Params: map[string]string{"database": "external"}},
		},
	})

	datasets := listDatasets(t, m, context.Background())
	if !datasets["otel-logs"].Active {
		t.Fatal("declared dataset is not active")
	}

	for name, d := range datasets {
		if want := name == "otel-logs"; d.Active != want {
			t.Errorf("dataset %q active = %v, want %v", name, d.Active, want)
		}
	}

}

func TestUnknownDatasetsShowNothing(t *testing.T) {
	// The deployment declares only a dataset this release has no pack for
	// (typo, or a dataset newer than this release). The declaration is
	// authoritative: surfacing other packs would be guidance known to be wrong
	// for this deployment.
	m := newWithDatasources(t, types.DatasourceInfo{
		Type:     "clickhouse",
		Name:     "clickhouse-raw",
		Contents: []types.DatasetBinding{{Dataset: "xatu_raw"}},
	})

	datasets := listDatasets(t, m, context.Background())
	for name, d := range datasets {
		if d.Active {
			t.Errorf("unknown-only declaration: dataset %q active", name)
		}
	}

}

func TestNoBindingsShowsAll(t *testing.T) {
	// Datasources without `contains` declarations (legacy) show all packs.
	m := newWithDatasources(t, types.DatasourceInfo{Type: "clickhouse", Name: "clickhouse-raw"})

	datasets := listDatasets(t, m, context.Background())
	for name, d := range datasets {
		if !d.Active {
			t.Errorf("no bindings: dataset %q inactive, want all active", name)
		}
	}

}

func TestExamplesStampedWithDataset(t *testing.T) {
	m := newLoaded(t)

	contributors := map[string]bool{}
	for _, example := range m.Examples()["network_health"].Examples {
		contributors[example.Dataset] = true
	}
	if !contributors["xatu-raw"] || !contributors["xatu-cbt"] {
		t.Fatalf("missing contributors: %v", contributors)
	}
	for key, cat := range m.Examples() {
		for _, ex := range cat.Examples {
			if ex.Dataset == "" {
				t.Fatalf("category %q example %q has no dataset stamp", key, ex.Name)
			}
		}
	}
}

func TestDatasetDetailResource(t *testing.T) {
	m := newWithDatasources(t, types.DatasourceInfo{
		Type: "clickhouse",
		Name: "clickhouse-raw",
		Contents: []types.DatasetBinding{
			{Dataset: "otel-logs", Params: map[string]string{"database": "external"}, Notes: "hosted logs"},
		},
	})

	out, err := m.handleDatasetDetail(context.Background(), "datasets://otel-logs")
	if err != nil {
		t.Fatalf("handleDatasetDetail() error = %v", err)
	}

	for _, want := range []string{
		"clickhouse-raw",
		"database=external",
		"hosted logs",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dataset guide missing %q", want)
		}
	}

	if _, err := m.handleDatasetDetail(context.Background(), "datasets://nope"); err == nil {
		t.Error("expected error for unknown dataset")
	}
}

type callerKey struct{}

func TestCallersSeeTheirOwnPlacements(t *testing.T) {
	visible := map[string][]types.DatasourceInfo{
		"alice": {
			{Type: "clickhouse", Name: "public", Contents: []types.DatasetBinding{{Dataset: "otel-logs", Notes: "public logs"}}},
		},
		"bob": {
			{Type: "clickhouse", Name: "public", Contents: []types.DatasetBinding{{Dataset: "otel-logs", Notes: "public logs"}}},
			{Type: "clickhouse", Name: "restricted", Contents: []types.DatasetBinding{
				{Dataset: "otel-logs", Notes: "restricted logs"},
				{Dataset: "xatu-raw", Params: map[string]string{"database": "default"}},
			}},
		},
	}

	m := newLoaded(t)
	m.SetCaller(module.Caller{
		Datasources: func(ctx context.Context) ([]types.DatasourceInfo, error) {
			return visible[ctx.Value(callerKey{}).(string)], nil
		},
	})

	alice := context.WithValue(context.Background(), callerKey{}, "alice")
	bob := context.WithValue(context.Background(), callerKey{}, "bob")

	aliceList := listDatasets(t, m, alice)
	if got := aliceList["otel-logs"].Placements; len(got) != 1 || got[0].Datasource != "public" {
		t.Errorf("alice otel-logs placements = %+v, want only public", got)
	}

	if aliceList["xatu-raw"].Active {
		t.Error("alice sees xatu-raw active, but none of her datasources declares it")
	}

	bobList := listDatasets(t, m, bob)
	if got := bobList["otel-logs"].Placements; len(got) != 2 || got[0].Datasource != "public" || got[1].Datasource != "restricted" {
		t.Errorf("bob otel-logs placements = %+v, want public and restricted", got)
	}

	if got := bobList["xatu-raw"].Placements; !bobList["xatu-raw"].Active || len(got) != 1 || got[0].Datasource != "restricted" || got[0].Params["database"] != "default" {
		t.Errorf("bob xatu-raw = %+v, want active on restricted with database=default", bobList["xatu-raw"])
	}

	aliceGuide, err := m.handleDatasetDetail(alice, "datasets://otel-logs")
	if err != nil {
		t.Fatalf("alice guide: %v", err)
	}

	if !strings.Contains(aliceGuide, "public logs") || strings.Contains(aliceGuide, "restricted") {
		t.Errorf("alice guide should show only the public placement, got:\n%s", aliceGuide)
	}

	bobGuide, err := m.handleDatasetDetail(bob, "datasets://otel-logs")
	if err != nil {
		t.Fatalf("bob guide: %v", err)
	}

	if !strings.Contains(bobGuide, "public logs") || !strings.Contains(bobGuide, "restricted logs") {
		t.Errorf("bob guide should show both placements, got:\n%s", bobGuide)
	}
}

func TestDatasourcesErrorIsReturned(t *testing.T) {
	errDenied := errors.New("proxy said no")

	m := newLoaded(t)
	m.SetCaller(module.Caller{
		Datasources: func(context.Context) ([]types.DatasourceInfo, error) { return nil, errDenied },
	})

	for _, uri := range []string{"datasets://list", "datasets://otel-logs"} {
		if _, err := m.handleDatasetDetail(context.Background(), uri); !errors.Is(err, errDenied) {
			t.Errorf("%s error = %v, want %v", uri, err, errDenied)
		}
	}
}

func TestCallerWithoutClickHouseSeesNoActiveDatasets(t *testing.T) {
	m := newWithDatasources(t, types.DatasourceInfo{Type: "prometheus", Name: "metrics"})

	summaries := listDatasets(t, m, context.Background())
	if len(summaries) == 0 {
		t.Fatal("datasets list is empty, want every pack listed")
	}

	for name, d := range summaries {
		if d.Active {
			t.Errorf("dataset %q is active for a caller with no ClickHouse datasource", name)
		}
	}
}
