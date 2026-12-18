package commands

import (
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

func serviceNetworks(path, short, empty, header string) *spec {
	return run(path, short).table(catalog.Table{Rows: "networks", Empty: empty, Columns: columns(header, "{{.name}}", "URL", "{{.url}}")})
}

const doraLong = `Query the Dora beacon chain explorer for network status, validators, and slots.

Examples:
  panda dora networks
  panda dora overview hoodi
  panda dora validator hoodi 12345
  panda dora validators hoodi --status active_exiting
  panda dora slot hoodi 1000000
  panda dora epoch hoodi 100
  panda dora link slot hoodi 1000000`

const doraOverviewTemplate = `{{with .network_info}}Network:	{{.network_name}}
{{end}}Current epoch:	{{.current_epoch}}
Current slot:	{{.current_slot}}
Current epoch start slot:	{{.current_epoch_start_slot}}
Finalized epoch:	{{.finalized_epoch}}
Finalized epoch start slot:	{{.finalized_epoch_start_slot}}
Epochs since finality:	{{.epochs_since_finality}}
Finalizing:	{{.finalizing}}
Synced:	{{.is_synced}}
{{with .participation}}{{with .rate}}Participation rate:	{{decimals 2 .}}%
{{end}}{{end}}Active validators:	{{.active_validator_count}}
Total validators:	{{.total_validator_count}}
Pending validators:	{{.pending_validator_count}}
Exited validators:	{{.exited_validator_count}}
{{if .data_quality_warnings}}Data warning:	{{join .data_quality_warnings "; "}}
{{end}}`

const doraValidatorTemplate = `Index:	{{.validatorindex}}
Pubkey:	{{.pubkey}}
{{if .name}}Name:	{{.name}}
{{end}}Status:	{{.status}}
Online:	{{.isonline}}
Slashed:	{{.slashed}}
Balance:	{{gwei .balance}}
Effective balance:	{{gwei .effectivebalance}}
Activation eligibility epoch:	{{epoch .activationeligibilityepoch}}
Activation epoch:	{{epoch .activationepoch}}
Exit epoch:	{{epoch .exitepoch}}
Withdrawable epoch:	{{epoch .withdrawableepoch}}
Withdrawal credentials:	{{.withdrawalcredentials}}
`

func doraCommands() map[string][]*spec {
	networks := listNames(operations.DoraListNetworks.ID, "networks")
	on := func(s *spec) *spec { return s.complete("network", networks) }

	return map[string][]*spec{
		operations.DoraListNetworks.ID: {serviceNetworks("dora networks", "List networks with Dora explorers", "No networks with Dora explorers found.", "NAME")},
		operations.DoraGetNetworkOverview.ID: {
			on(run("dora overview", "Get network overview").args("network").template(doraOverviewTemplate)),
		},
		operations.DoraGetValidator.ID: {
			on(run("dora validator", "Get a validator's status, balances and epochs").args("network", "index_or_pubkey").template(doraValidatorTemplate)),
		},
		operations.DoraGetValidators.ID: {
			on(run("dora validators", "List the first page of validators with status and balances").args("network").
				flag("limit", "limit", "Maximum validators; defaults to 100, Dora caps it at 1000").
				flag("status", "status", "Comma-separated statuses, e.g. active_ongoing,exited_slashed").
				table(catalog.Table{
					Rows: "validators", Empty: "No validators found.", Footer: "{{.count}} of {{.total_count}} validators\n",
					Columns: columns("INDEX", "{{.index}}", "STATUS", "{{.status}}", "BALANCE", "{{gwei .balance}}",
						"EFFECTIVE BALANCE", "{{gwei .effective_balance}}", "SLASHED", "{{.slashed}}", "NAME", "{{.name}}"),
				})),
		},
		operations.DoraGetSlot.ID: {on(run("dora slot", "Get slot details (always JSON)").args("network", "slot_or_hash").json())},
		operations.DoraGetEpoch.ID: {
			on(run("dora epoch", "Get epoch summary (always JSON)").args("network", "epoch").long(`
Get the Dora summary for a single epoch (always JSON).

The summary fields use Dora's lowercase names (e.g. finalized,
globalparticipationrate, attestationscount).

Query a COMPLETED epoch. A future epoch is refused, and the head
(in-progress) epoch reports partial, artificially low participation because it
is still being filled. For a reliable snapshot use head_epoch - 1. The epoch
can also be latest or finalized.

Examples:
  panda dora epoch hoodi 100`).json()),
		},
		operations.DoraLinkValidator.ID: {on(run("dora link validator", "Print the Dora URL of a validator").args("network", "index_or_pubkey").template(linkTemplate))},
		operations.DoraLinkSlot.ID:      {on(run("dora link slot", "Print the Dora URL of a slot or beacon block root").args("network", "slot_or_hash").template(linkTemplate))},
		operations.DoraLinkEpoch.ID:     {on(run("dora link epoch", "Print the Dora URL of an epoch").args("network", "epoch").template(linkTemplate))},
		operations.DoraLinkAddress.ID:   {on(run("dora link address", "Print the Dora URL of an execution address").args("network", "address").template(linkTemplate))},
		operations.DoraLinkBlock.ID: {
			on(run("dora link block", "Print the Dora URL of an execution block by number or hash").args("network", "number_or_hash").template(linkTemplate)),
		},
	}
}

const forkyLong = `Query Forky for fork-choice snapshots (frames) captured from beacon nodes.

Examples:
  panda forky networks
  panda forky now mainnet
  panda forky spec mainnet
  panda forky frames mainnet --slot 7654321
  panda forky frames mainnet --event-source xatu_reorg_event --limit 10
  panda forky frame mainnet 0d2855c9-cf83-4b0a-9d83-041f25d39bd5
  panda forky nodes mainnet
  panda forky labels mainnet
  panda forky link frame mainnet 0d2855c9-cf83-4b0a-9d83-041f25d39bd5`

func forkyFilter(path, short, template string) *spec {
	return run(path, short).args("network").
		flag("node", "node", "Filter by node name").
		flag("slot", "slot", "Filter by wall-clock slot").
		flag("epoch", "epoch", "Filter by wall-clock epoch").
		flag("label", "labels", "Filter by label (repeatable, all must match)").
		flag("client", "consensus_client", "Filter by consensus client (e.g. lighthouse)").
		flag("event-source", "event_source", "Filter by event source (beacon_node, xatu_polling, xatu_reorg_event)").
		flag("before", "before", "Only frames fetched at or before this RFC 3339 time").
		flag("after", "after", "Only frames fetched at or after this RFC 3339 time").
		flag("offset", "offset", "Pagination offset").
		flag("limit", "limit", "Maximum results to return (default 100)").
		template(template)
}

func forkyValues(list, empty string) string {
	return "{{if not ." + list + "}}" + empty + "\n{{else}}{{range ." + list + "}}{{.}}\n{{end}}{{end}}"
}

func forkyCommands() map[string][]*spec {
	networks := listNames(operations.ForkyListNetworks.ID, "networks")
	on := func(s *spec) *spec { return s.complete("network", networks) }

	return map[string][]*spec{
		operations.ForkyListNetworks.ID: {serviceNetworks("forky networks", "List networks with Forky instances", "No networks with Forky instances found.", "NAME")},
		operations.ForkyGetNow.ID: {
			on(run("forky now", "Get the network's current wall-clock slot and epoch").args("network").template("Slot:\t{{.slot}}\nEpoch:\t{{.epoch}}\n")),
		},
		operations.ForkyGetSpec.ID: {
			on(run("forky spec", "Get the network's chain spec").args("network").template(`Network:	{{.network_name}}
Seconds per slot:	{{.spec.seconds_per_slot}}
Slots per epoch:	{{.spec.slots_per_epoch}}
Genesis time:	{{utc .spec.genesis_time}}
`)),
		},
		operations.ForkyListFrames.ID: {
			on(forkyFilter("forky frames", "List fork-choice frame metadata", `{{if not .frames}}No frames found.
{{else}}Frames ({{.total}} total):
{{range .frames}}  {{.id}}  slot={{.wall_clock_slot}}  node={{.node}}  client={{.consensus_client}}  source={{.event_source}}  fetched={{utc .fetched_at}}
{{end}}{{end}}`)),
		},
		operations.ForkyGetFrame.ID:   {on(run("forky frame", "Get a full fork-choice frame by ID (always JSON)").args("network", "frame_id").json())},
		operations.ForkyListNodes.ID:  {on(forkyFilter("forky nodes", "List nodes with captured frames", forkyValues("nodes", "No nodes found.")))},
		operations.ForkyListSlots.ID:  {on(forkyFilter("forky slots", "List slots with captured frames", forkyValues("slots", "No slots found.")))},
		operations.ForkyListEpochs.ID: {on(forkyFilter("forky epochs", "List epochs with captured frames", forkyValues("epochs", "No epochs found.")))},
		operations.ForkyListLabels.ID: {on(forkyFilter("forky labels", "List labels on captured frames", forkyValues("labels", "No labels found.")))},
		operations.ForkyLinkFrame.ID: {
			on(run("forky link frame", "Print the Forky UI URL of a fork-choice frame").args("network", "frame_id").template(linkTemplate)),
		},
		operations.ForkyLinkNode.ID: {on(run("forky link node", "Print the Forky UI URL of a node's frames").args("network", "node").template(linkTemplate))},
	}
}

const tracoorLong = `Query Tracoor, the forensics archive that captures beacon states and
blocks, invalid ("bad") beacon blocks and blob sidecars rejected from
gossip, execution debug traces, and invalid execution blocks from a fleet
of nodes.

Listings return capture metadata; raw artifacts (SSZ/JSON, possibly gzip)
are served from the URL printed by 'panda tracoor url'.

Artifact types: beacon_state, beacon_block, beacon_bad_block,
beacon_bad_blob, execution_block_trace, execution_bad_block.

Examples:
  panda tracoor networks
  panda tracoor states mainnet --slot 14535165
  panda tracoor bad-blocks mainnet --after 2026-06-01T00:00:00Z
  panda tracoor bad-blocks mainnet --count
  panda tracoor count mainnet execution_bad_block --after 2026-06-01T00:00:00Z
  panda tracoor traces mainnet --block-number 23000000
  panda tracoor unique mainnet beacon_state node beacon_implementation
  panda tracoor url mainnet beacon_state <id>
  panda tracoor link mainnet beacon_bad_block`

type tracoorListing struct {
	name, short, artifact, root string
	execution                   bool
}

var tracoorListings = []tracoorListing{
	{"states", "List captured beacon states (SSZ snapshots)", "beacon_state", "state_root", false},
	{"blocks", "List captured beacon blocks", "beacon_block", "block_root", false},
	{"bad-blocks", "List invalid beacon blocks rejected from gossip", "beacon_bad_block", "block_root", false},
	{"bad-blobs", "List invalid blob sidecars rejected from gossip", "beacon_bad_blob", "block_root", false},
	{"traces", "List execution debug_traceBlock captures", "execution_block_trace", "", true},
	{"bad-execution-blocks", "List invalid execution blocks (debug_getBadBlocks)", "execution_bad_block", "", true},
}

const (
	beaconCaptures = `{{if not .captures}}No captures found.
{{else}}{{range .captures}}  slot={{.slot}}{{if .index}}  index={{.index}}{{end}}  {{.node}} ({{.beacon_implementation}})  root={{default .block_root .state_root}}  id={{.id}}  fetched_at={{.fetched_at}}
{{end}}{{end}}`
	executionCaptures = `{{if not .captures}}No captures found.
{{else}}{{range .captures}}  block={{.block_number}}  {{.node}} ({{.execution_implementation}})  hash={{.block_hash}}  id={{.id}}  fetched_at={{.fetched_at}}
{{end}}{{end}}`
	countTemplate = "{{.count}}\n"
)

func tracoorFilters(s *spec, l tracoorListing) *spec {
	s.flag("node", "node", "Filter by node name").
		flag("node-version", "node_version", "Filter by node version").
		flag("before", "before", "Only captures fetched at or before this RFC 3339 timestamp").
		flag("after", "after", "Only captures fetched at or after this RFC 3339 timestamp").
		flag("extra-data", "block_extra_data", "Filter by block extra-data string")

	if l.execution {
		return s.flag("implementation", "execution_implementation", "Filter by client implementation (e.g. geth)").
			flag("block-number", "block_number", "Filter by execution block number")
	}

	return s.flag("implementation", "beacon_implementation", "Filter by client implementation (e.g. lighthouse)").
		flag("root", l.root, "Filter by "+l.root).
		flag("index", "index", "Filter by blob index")
}

func tracoorCommands() map[string][]*spec {
	networks := listNames(operations.TracoorListNetworks.ID, "networks")
	on := func(s *spec) *spec { return s.complete("network", networks) }

	list := []*spec{}
	count := []*spec{
		on(run("tracoor count", "Count the captures of an artifact type that match the filters").args("network", "artifact").
			flag("extra-data", "block_extra_data", "Filter by block extra-data string").template(countTemplate)),
	}

	for _, l := range tracoorListings {
		path := "tracoor " + l.name
		render := beaconCaptures

		if l.execution {
			render = executionCaptures
		}

		list = append(list, on(tracoorFilters(run(path, l.short).args("network").fixed("artifact", l.artifact), l).
			flag("id", "id", "Fetch a single capture by ID").
			flag("offset", "offset", "Pagination offset").
			flag("limit", "limit", "Maximum captures to return (default 100)").
			flag("order", "order_by", `Sort order (default "fetched_at DESC")`).
			template(render)))
		count = append(count, on(tracoorFilters(run(path, l.short).args("network").fixed("artifact", l.artifact), l).
			selectedBy("count", "Print only the number of matching captures").template(countTemplate)))
	}

	return map[string][]*spec{
		operations.TracoorListNetworks.ID: {serviceNetworks("tracoor networks", "List networks with Tracoor instances", "No networks with Tracoor instances found.", "NAME")},
		operations.TracoorGetConfig.ID: {
			on(run("tracoor config", "Show the instance's Ethereum network-config and tool settings (always JSON)").args("network").json()),
		},
		operations.TracoorCountArtifacts.ID: count,
		operations.TracoorListArtifacts.ID:  list,
		operations.TracoorListUniqueValues.ID: {
			on(run("tracoor unique", "List distinct values for fields of an artifact type (e.g. node, beacon_implementation)").
				args("network", "artifact", "fields...").
				template(`{{$found := false}}{{range $field, $values := .}}{{if $values}}{{$found = true}}{{$field}}:
{{range $values}}  {{.}}
{{end}}{{end}}{{end}}{{if not $found}}No values found.
{{end}}`)),
		},
		operations.TracoorDownloadURL.ID: {
			on(run("tracoor url", "Print the raw artifact download URL for a capture (SSZ/JSON, possibly gzip)").args("network", "artifact", "id").template(linkTemplate)),
		},
		operations.TracoorLinkArtifact.ID: {
			on(run("tracoor link", "Print a deep link to an artifact listing or capture in the Tracoor web UI").args("network", "artifact", "id?").template(linkTemplate)),
		},
	}
}

const blockArchiveLong = `Fetch canonical beacon blocks (SSZ or decoded JSON) from the public block archive.

Block-root lookups are intended to be sourced from clickhouse (clickhouse-raw) — this
command group is the raw-data fetcher, not a search/index API.

Examples:
  panda block-archive networks
  panda block-archive download mainnet 9000000 0x... --out block.ssz
  panda block-archive get mainnet 9000000 0x...
  panda block-archive link mainnet 9000000 0x...`

func blockArchiveCommands() map[string][]*spec {
	networks := catalog.Table{
		Rows: "networks", Empty: "No networks reported by the block archive.",
		Columns: columns("NETWORK", "{{.name}}", "STATUS", "{{.status}}", "POLLING", "{{if .polling}}yes{{else}}no{{end}}", "SOURCE", "{{.source}}"),
	}
	short := "List networks served by the archive (active by default; use --all to include inactive)"

	return map[string][]*spec{
		operations.BlockArchiveListNetworks.ID: {
			run("block-archive networks", short).fixed("active", true).table(networks),
			run("block-archive networks", short).selectedBy("all", "Include inactive networks the archive has historical blocks for").table(networks),
		},
		operations.BlockArchiveGetBlockJSON.ID: {
			run("block-archive get", "Get the decoded JSON SignedBeaconBlock and its fork (always JSON)").args("network", "slot", "block_root").json(),
		},
		operations.BlockArchiveLink.ID: {
			run("block-archive link", "Print a browser link for a (network, slot, block_root)").args("network", "slot", "block_root").template(linkTemplate),
		},
	}
}
