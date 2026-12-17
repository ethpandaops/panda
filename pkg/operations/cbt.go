package operations

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

type CBTListNetworksArgs struct{}

type CBTNetworkArgs struct {
	Network string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
}

type CBTListModelsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	Type     string `json:"type,omitempty" enum:"external,transformation" description:"Only models of this type"`
	Database string `json:"database,omitempty" description:"Only models in this database"`
	Search   string `json:"search,omitempty" description:"Only models whose id contains this text"`
}

type CBTListExternalModelsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	Database string `json:"database,omitempty" description:"Only models in this database"`
}

type CBTModelArgs struct {
	Network string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID      string `json:"id" required:"true" description:"Model id as database.table, e.g. mainnet.fct_block or default.canonical_beacon_block"`
}

type CBTExternalBoundsArgs struct {
	Network string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID      string `json:"id,omitempty" description:"External model id as database.table; omit for every external model"`
}

type CBTListTransformationsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	Database string `json:"database,omitempty" description:"Only models in this database"`
	Type     string `json:"type,omitempty" enum:"scheduled,incremental" description:"Only transformations of this type"`
	Status   string `json:"status,omitempty" enum:"success,failed,running,pending" description:"Only transformations whose last run has this status"`
}

type CBTTransformationsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID       string `json:"id,omitempty" description:"Transformation id as database.table; omit for every transformation"`
	Database string `json:"database,omitempty" description:"Only transformations in this database; ignored when id is set"`
}

type CBTDebugCoverageArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID       string `json:"id" required:"true" description:"Incremental transformation id as database.table"`
	Position uint64 `json:"position" required:"true" description:"Position in the model's interval unit: unix seconds for slot-based models, block number for block-based ones"`
}

type CBTNetwork struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type CBTNetworks struct {
	Networks []CBTNetwork `json:"networks"`
}

type CBTModelSummary struct {
	ID          string  `json:"id" required:"true"`
	Database    string  `json:"database" required:"true"`
	Table       string  `json:"table" required:"true"`
	Type        string  `json:"type" required:"true"`
	Description *string `json:"description,omitempty"`
	HasOverride *bool   `json:"has_override,omitempty"`
	IsDisabled  *bool   `json:"is_disabled,omitempty"`
}

type CBTModels struct {
	Models []CBTModelSummary `json:"models" required:"true"`
	Total  int64             `json:"total" required:"true"`
}

type CBTExternalModel struct {
	ID          string                    `json:"id" required:"true"`
	Database    string                    `json:"database" required:"true"`
	Table       string                    `json:"table" required:"true"`
	Description *string                   `json:"description,omitempty"`
	Cache       *CBTExternalCache         `json:"cache,omitempty"`
	Interval    *CBTExternalInterval      `json:"interval,omitempty"`
	Lag         *int64                    `json:"lag,omitempty"`
	HasOverride *bool                     `json:"has_override,omitempty"`
	IsDisabled  *bool                     `json:"is_disabled,omitempty"`
	Metadata    *CBTExternalModelMetadata `json:"metadata,omitempty"`
}

type CBTExternalCache struct {
	FullScanInterval        *string `json:"full_scan_interval,omitempty"`
	IncrementalScanInterval *string `json:"incremental_scan_interval,omitempty"`
}

type CBTExternalInterval struct {
	Type *string `json:"type,omitempty"`
}

type CBTExternalModelMetadata struct {
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	LastSyncedAt *time.Time `json:"last_synced_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	RowCount     *int64     `json:"row_count,omitempty"`
	SizeBytes    *int64     `json:"size_bytes,omitempty"`
}

type CBTExternalModels struct {
	Models []CBTExternalModel `json:"models" required:"true"`
	Total  int64              `json:"total" required:"true"`
}

type CBTExternalBounds struct {
	ID                  string     `json:"id" required:"true"`
	Min                 int64      `json:"min" required:"true"`
	Max                 int64      `json:"max" required:"true"`
	PreviousMin         *int64     `json:"previous_min,omitempty"`
	PreviousMax         *int64     `json:"previous_max,omitempty"`
	InitialScanComplete *bool      `json:"initial_scan_complete,omitempty"`
	InitialScanStarted  *time.Time `json:"initial_scan_started,omitempty"`
	LastFullScan        *time.Time `json:"last_full_scan,omitempty"`
	LastIncrementalScan *time.Time `json:"last_incremental_scan,omitempty"`
}

// CBTExternalBoundsList lists external model bounds. Asked for one model, it
// holds that model alone.
type CBTExternalBoundsList struct {
	Bounds []CBTExternalBounds `json:"bounds" required:"true"`
	Total  int64               `json:"total" required:"true"`
}

type CBTTransformation struct {
	ID          string                     `json:"id" required:"true"`
	Database    string                     `json:"database" required:"true"`
	Table       string                     `json:"table" required:"true"`
	Type        string                     `json:"type" required:"true"`
	ContentType string                     `json:"content_type" required:"true"`
	Content     string                     `json:"content" required:"true"`
	Description *string                    `json:"description,omitempty"`
	DependsOn   []CBTDependency            `json:"depends_on,omitempty"`
	Tags        []string                   `json:"tags,omitempty"`
	Schedule    *string                    `json:"schedule,omitempty"`
	Schedules   *CBTSchedules              `json:"schedules,omitempty"`
	Interval    *CBTTransformationInterval `json:"interval,omitempty"`
	Fill        *CBTFill                   `json:"fill,omitempty"`
	Limits      *CBTLimits                 `json:"limits,omitempty"`
	HasOverride *bool                      `json:"has_override,omitempty"`
	IsDisabled  *bool                      `json:"is_disabled,omitempty"`
	Metadata    *CBTTransformationMetadata `json:"metadata,omitempty"`
}

// CBTDependency is one entry of a transformation's depends_on: a model the
// transformation requires (Model), or a group of models of which it requires
// at least one (AnyOf). Its JSON is the model id or the list of ids.
type CBTDependency struct {
	Model string
	AnyOf []string
}

func (d CBTDependency) MarshalJSON() ([]byte, error) {
	if d.AnyOf != nil {
		return json.Marshal(d.AnyOf)
	}

	return json.Marshal(d.Model)
}

func (d *CBTDependency) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		d.Model, d.AnyOf = "", nil

		return json.Unmarshal(data, &d.AnyOf)
	}

	if err := json.Unmarshal(data, &d.Model); err != nil {
		return fmt.Errorf("a dependency is a model id or a list of them: %w", err)
	}

	d.AnyOf = nil

	return nil
}

type CBTSchedules struct {
	Forwardfill *string `json:"forwardfill,omitempty"`
	Backfill    *string `json:"backfill,omitempty"`
}

type CBTTransformationInterval struct {
	Type *string `json:"type,omitempty"`
	Min  *int64  `json:"min,omitempty"`
	Max  *int64  `json:"max,omitempty"`
}

type CBTFill struct {
	Direction        *string `json:"direction,omitempty"`
	AllowGapSkipping *bool   `json:"allow_gap_skipping,omitempty"`
	Buffer           *int64  `json:"buffer,omitempty"`
}

type CBTLimits struct {
	Min *int64 `json:"min,omitempty"`
	Max *int64 `json:"max,omitempty"`
}

type CBTTransformationMetadata struct {
	CreatedAt     *time.Time `json:"created_at,omitempty"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastRunStatus *string    `json:"last_run_status,omitempty"`
	RowCount      *int64     `json:"row_count,omitempty"`
	SizeBytes     *int64     `json:"size_bytes,omitempty"`
}

type CBTTransformations struct {
	Models []CBTTransformation `json:"models" required:"true"`
	Total  int64               `json:"total" required:"true"`
}

type CBTRange struct {
	Position int64 `json:"position" required:"true"`
	Interval int64 `json:"interval" required:"true"`
}

type CBTCoverage struct {
	ID     string     `json:"id" required:"true"`
	Ranges []CBTRange `json:"ranges" required:"true"`
}

// CBTCoverageList lists the processed ranges of incremental transformations.
// Asked for one transformation, it holds that transformation alone.
type CBTCoverageList struct {
	Coverage []CBTCoverage `json:"coverage" required:"true"`
	Total    int64         `json:"total" required:"true"`
}

type CBTScheduledRun struct {
	ID      string     `json:"id" required:"true"`
	LastRun *time.Time `json:"last_run,omitempty"`
}

// CBTScheduledRuns lists the last runs of scheduled transformations. Asked
// for one transformation, it holds that transformation alone.
type CBTScheduledRuns struct {
	Runs  []CBTScheduledRun `json:"runs" required:"true"`
	Total int64             `json:"total" required:"true"`
}

type CBTIntervalStep struct {
	Name       string  `json:"name" required:"true"`
	Expression *string `json:"expression,omitempty"`
	Format     *string `json:"format,omitempty"`
}

// CBTIntervalTypes maps each interval type, such as slot or block, to the
// steps that turn a position into units people read.
type CBTIntervalTypes struct {
	IntervalTypes map[string][]CBTIntervalStep `json:"interval_types" required:"true"`
}

type CBTCoverageDebug struct {
	ModelID       string               `json:"model_id" required:"true"`
	Position      int64                `json:"position" required:"true"`
	Interval      int64                `json:"interval" required:"true"`
	EndPosition   *int64               `json:"end_position,omitempty"`
	CanProcess    bool                 `json:"can_process" required:"true"`
	ModelCoverage CBTModelCoverage     `json:"model_coverage" required:"true"`
	Dependencies  []CBTDependencyDebug `json:"dependencies" required:"true"`
	Validation    CBTValidation        `json:"validation" required:"true"`
}

type CBTModelCoverage struct {
	HasData         bool       `json:"has_data" required:"true"`
	FirstPosition   int64      `json:"first_position" required:"true"`
	LastEndPosition int64      `json:"last_end_position" required:"true"`
	RangesInWindow  []CBTRange `json:"ranges_in_window,omitempty"`
	GapsInWindow    []CBTGap   `json:"gaps_in_window,omitempty"`
}

type CBTDependencyDebug struct {
	ID                string               `json:"id" required:"true"`
	Type              string               `json:"type" required:"true"`
	NodeType          string               `json:"node_type" required:"true"`
	Bounds            CBTBounds            `json:"bounds" required:"true"`
	Blocking          *bool                `json:"blocking,omitempty"`
	CoverageStatus    *string              `json:"coverage_status,omitempty"`
	IsIncremental     *bool                `json:"is_incremental,omitempty"`
	Gaps              []CBTGap             `json:"gaps,omitempty"`
	ChildDependencies []CBTDependencyDebug `json:"child_dependencies,omitempty"`
	OrGroupMembers    []CBTDependencyDebug `json:"or_group_members,omitempty"`
}

type CBTBounds struct {
	HasData    bool   `json:"has_data" required:"true"`
	Min        int64  `json:"min" required:"true"`
	Max        int64  `json:"max" required:"true"`
	LagApplied *int64 `json:"lag_applied,omitempty"`
}

type CBTGap struct {
	Start           int64 `json:"start" required:"true"`
	End             int64 `json:"end" required:"true"`
	Size            int64 `json:"size" required:"true"`
	OverlapsRequest *bool `json:"overlaps_request,omitempty"`
}

type CBTValidation struct {
	InBounds          bool             `json:"in_bounds" required:"true"`
	HasDependencyGaps bool             `json:"has_dependency_gaps" required:"true"`
	NextValidPosition *int64           `json:"next_valid_position,omitempty"`
	ValidRange        *CBTValidRange   `json:"valid_range,omitempty"`
	BlockingGaps      []CBTBlockingGap `json:"blocking_gaps,omitempty"`
	Reasons           []string         `json:"reasons,omitempty"`
}

type CBTValidRange struct {
	Min int64 `json:"min" required:"true"`
	Max int64 `json:"max" required:"true"`
}

type CBTBlockingGap struct {
	DependencyID string `json:"dependency_id" required:"true"`
	Gap          CBTGap `json:"gap" required:"true"`
}

type CBTLink struct {
	URL string `json:"url"`
}
