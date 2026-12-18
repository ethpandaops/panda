package commands

import (
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

const datasourcesTemplate = `{{- if not .datasources}}No datasources found.
{{else}}DATASOURCE	TYPE	DATASETS{{if option "details"}}	DESCRIPTION{{end}}
{{range sortby .datasources "type" "name"}}{{.name}}	{{.type}}	{{join (uniq (pluck .contents "dataset")) ", "}}{{if option "details"}}	{{.description}}{{end}}
{{end}}
Dataset placements and notes: panda datasets · descriptions: panda datasources --details
{{end}}`

func listDatasources(path, short, typ string) *spec {
	return run(path, short).fixed("type", typ).template(datasourcesTemplate).option("details", "boolean", "Include datasource descriptions")
}

func datasourceCommands() map[string][]*spec {
	return map[string][]*spec{
		operations.DatasourcesList.ID: {
			run("datasources", "List available datasources from the server").section(catalog.SectionDiscovery).long(`
List all datasources exposed by the configured server, including
ClickHouse, Prometheus, Ethnode, and other discovered types.

Examples:
  panda datasources                     # List all datasources
  panda datasources --type clickhouse   # List only ClickHouse datasources
  panda datasources --details           # Include descriptions
  panda datasources --json              # Output as JSON`).
				flag("type", "type", "Filter by type (clickhouse, prometheus, ethnode, benchmarkoor)").
				option("details", "boolean", "Include datasource descriptions in text output").
				template(datasourcesTemplate),
			listDatasources("clickhouse list-datasources", "List available ClickHouse datasources", "clickhouse"),
			listDatasources("prometheus list-datasources", "List available Prometheus datasources", "prometheus"),
			listDatasources("ethnode list-datasources", "List available ethnode datasources", "ethnode"),
			listDatasources("benchmarkoor datasources", "List benchmarkoor datasources", "benchmarkoor"),
		},
	}
}

func networksTemplate(empty string) string {
	return `{{- if not .networks}}` + empty + `
{{else}}ID	NAME	STATUS	CHAIN_ID	DEVNET_GROUP
{{range sortby .networks "id"}}{{.id}}	{{.name}}	{{.status}}	{{if .chain_id}}{{.chain_id}}{{end}}	{{default "-" .devnet_group}}
{{end}}
Source: Cartographoor
{{end}}`
}

const (
	forkRows = `{{range sortby (entries .consensus) "value.epoch" "key"}}consensus	{{.key}}	epoch {{.value.epoch}}{{if .value.timestamp}} (ts {{.value.timestamp}}){{end}}
{{end}}{{range sortby (entries .execution) "value.block" "key"}}execution	{{.key}}	block {{.value.block}}{{if .value.timestamp}} (ts {{.value.timestamp}}){{end}}
{{end}}`
	forkTable    = "LAYER\tFORK\tACTIVATION\n" + forkRows
	clientRows   = "{{range .clients}}{{.name}}\t{{.version}}\n{{end}}"
	endpointRows = "{{range $service, $url := .endpoints}}{{$service}}\t{{$url}}\n{{end}}"
)

const networkInfoTemplate = `ID:	{{.id}}
{{if .name}}Name:	{{.name}}
{{end}}{{if .status}}Status:	{{.status}}
{{end}}{{if .chain_id}}Chain ID:	{{.chain_id}}
{{end}}{{if .devnet_group}}Devnet group:	{{.devnet_group}}
{{end}}{{if .genesis_time}}Genesis time:	{{.genesis_time}}
{{end}}{{if .description}}Description:	{{.description}}
{{end}}{{if .node_inventory_url}}Node inventory:	{{.node_inventory_url}}
{{end}}{{if .hive_url}}Hive:	{{.hive_url}}
{{end}}{{with .forks}}{{if or .consensus .execution}}
Forks:
` + forkTable + `{{end}}{{end}}{{if .clients}}
Clients:
CLIENT	VERSION
` + clientRows + `{{end}}{{if .endpoints}}
Endpoints:
SERVICE	URL
` + endpointRows + `{{end}}`

func networkDetailCommands(parent string) []*spec {
	return []*spec{
		run(parent+" info", "Show full details for a network or devnet").args("network").template(networkInfoTemplate),
		run(parent+" forks", "Show the fork schedule for a network or devnet").args("network").
			template(`{{with .forks}}{{if or .consensus .execution}}` + forkTable + `{{else}}No forks advertised for "{{$.id}}".
{{end}}{{else}}No forks advertised for "{{.id}}".
{{end}}`),
		run(parent+" clients", "Show client images and versions for a network or devnet").args("network").
			template(`{{if .clients}}CLIENT	VERSION` + "\n" + clientRows + `{{else}}No client images advertised for "{{.id}}".` + "\n{{end}}"),
		run(parent+" endpoints", "Show service endpoints (rpc, beacon, dora, ...) for a network or devnet").args("network").
			template(`{{if .endpoints}}SERVICE	URL` + "\n" + endpointRows + `{{else}}No service endpoints advertised for "{{.id}}".` + "\n{{end}}"),
	}
}

func networkCommands() map[string][]*spec {
	networks := networksTemplate("No active networks found.")
	devnets := networksTemplate("No active devnets found.")

	get := networkDetailCommands("networks")
	get = append(get, networkDetailCommands("devnets")...)

	for _, s := range get {
		s.complete("network", listNames(operations.DoraListNetworks.ID, "networks"))
	}

	return map[string][]*spec{
		operations.NetworkList.ID: {
			run("networks", "List active networks from Cartographoor").alias("network").section(catalog.SectionDiscovery).long(`
List active Ethereum networks from the authoritative Cartographoor-backed
network inventory.

Examples:
  panda networks
  panda networks --devnets
  panda devnets
  panda devnet list
  panda networks -o json
  panda networks info fusaka-devnet-3
  panda networks forks fusaka-devnet-3
  panda networks clients fusaka-devnet-3
  panda networks endpoints fusaka-devnet-3`).flag("devnets", "devnets_only", "Only show active devnet networks").template(networks),
			run("networks list", "List active networks").flag("devnets", "devnets_only", "Only show active devnet networks").template(networks),
			run("devnets", "List active devnets from Cartographoor").alias("devnet").section(catalog.SectionDiscovery).long(`
List active devnet network ids from the authoritative Cartographoor-backed
network inventory.

Examples:
  panda devnets
  panda devnet list
  panda networks --devnets
  panda devnets -o json
  panda devnets info fusaka-devnet-3
  panda devnets endpoints fusaka-devnet-3
  panda devnets group fusaka
  panda devnets services
  panda devnets request glamsterdam-devnet-8 spamoor GET /api/spammers
  panda devnets token glamsterdam-devnet-8`).fixed("devnets_only", true).template(devnets),
			run("devnets list", "List active devnets").fixed("devnets_only", true).template(devnets),
		},
		operations.NetworkGroup.ID: {
			run("devnets group", "List the devnets in a devnet group").args("group").template(networksTemplate("No devnets in group {{.group}}.")),
		},
		operations.NetworkGet.ID: get,
	}
}

func resourceCommands() map[string][]*spec {
	return map[string][]*spec{
		operations.ResourcesList.ID: {
			run("resources", "List and read server resources").section(catalog.SectionDiscovery).long(`
List available server resources or read a specific resource by URI.

Resources expose datasource metadata, documentation, and guides that are
also available to MCP-connected clients.

Examples:
  panda resources
  panda resources panda://getting-started
  panda resources datasets://list
  panda resources read panda://getting-started
  panda resources read networks://active
  panda resources read clickhouse://tables/<cluster>/<database>
  panda resources -o json`).template(resourcesTemplate),
			run("resources list", "List available server resources").template(resourcesTemplate),
		},
		operations.ResourcesRead.ID: {
			run("resources", "Read a resource by URI").args("uri").when("uri").hint(resourceCandidates).media(),
			run("resources read", "Read a resource by URI").alias("get").args("uri").long(`
Read a specific resource by its URI and print the content.

Examples:
  panda resources read panda://getting-started
  panda resources read networks://active
  panda resources read datasets://list -o json
  panda resources read datasources://clickhouse`).hint(resourceCandidates).media(),
		},
	}
}

const resourceCandidates = `{{with .error.answer}}{{with .candidates}}did you mean:
{{range .}}  panda read {{.uri}}{{if .title}}  — {{.title}}{{end}}
{{end}}{{end}}{{end}}`

const resourcesTemplate = `{{- if .resources}}Resources:
{{range sortby .resources "uri"}}  {{printf "%-42s" .uri}}  {{default .name .description}}
{{end}}{{end}}{{if .templates}}
Templates:
{{range sortby .templates "uri_template"}}  {{printf "%-42s" .uri_template}}  {{default .name .description}}
{{end}}{{end}}
Read a resource: panda resources <uri>
`

func specsCommands() map[string][]*spec {
	return map[string][]*spec{
		operations.SpecsGetConstant.ID: {
			run("specs constant", "Show a constant's value, from the latest fork that sets it unless --fork is given").args("name").
				flag("fork", "fork", "Fork to read the constant from").
				template("{{.name}} = {{.value}} ({{.fork}})\n"),
		},
		operations.SpecsListConstants.ID: {
			run("specs constants", "List constants, presets and configuration variables").
				flag("fork", "fork", "Only constants of this fork").
				flag("prefix", "prefix", "Only constants whose name starts with this").
				table(catalog.Table{Rows: "constants", Empty: "No constants found.", Columns: columns("NAME", "{{.name}}", "VALUE", "{{.value}}", "FORK", "{{.fork}}")}),
		},
		operations.SpecsGetSpec.ID: {
			run("specs get", "Print a spec document, such as electra beacon-chain").args("fork", "topic").template("{{.content}}\n"),
		},
	}
}

var moduleGroups = []catalog.Group{
	{Path: []string{"specs"}, Section: catalog.SectionDiscovery, Short: "Read consensus-spec constants and documents", Long: `Read the consensus specs: constants, presets and configuration variables
by fork, and the spec documents themselves.

Examples:
  panda specs constant SLOTS_PER_EPOCH
  panda specs constant MAX_BLOBS_PER_BLOCK --fork deneb
  panda specs constants --prefix MAX_ --fork electra
  panda specs get electra beacon-chain`},
	{Path: []string{"clickhouse"}, Section: catalog.SectionDirect, Short: "Query ClickHouse databases", Long: clickhouseLong},
	{Path: []string{"prometheus"}, Section: catalog.SectionDirect, Short: "Query Prometheus metrics", Long: prometheusLong},
	{Path: []string{"dora"}, Section: catalog.SectionDirect, Short: "Query Dora beacon chain explorer", Long: doraLong},
	{Path: []string{"dora", "link"}, Short: "Print Dora explorer URLs for validators, slots, epochs, addresses and blocks"},
	{Path: []string{"forky"}, Section: catalog.SectionDirect, Short: "Query Forky fork-choice snapshots", Long: forkyLong},
	{Path: []string{"forky", "link"}, Short: "Print Forky UI URLs for frames and nodes"},
	{Path: []string{"tracoor"}, Section: catalog.SectionDirect, Short: "Query Tracoor forensics archives: beacon states, bad blocks/blobs, execution traces", Long: tracoorLong},
	{Path: []string{"block-archive"}, Section: catalog.SectionDirect, Short: "Fetch raw beacon blocks from the block archive", Long: blockArchiveLong},
	{Path: []string{"ethnode"}, Section: catalog.SectionDirect, Short: "Query Ethereum beacon and execution nodes", Long: ethnodeLong},
	{Path: []string{"cbt"}, Section: catalog.SectionDirect, Short: "Query CBT pipeline status: models, table bounds, coverage", Long: cbtLong},
	{Path: []string{"benchmarkoor"}, Section: catalog.SectionDirect, Short: "Query execution-client benchmark results: runs, suites, throughput", Long: benchmarkoorLong},
	{Path: []string{"workflow"}, Section: catalog.SectionWorkflow, Short: "Dispatch the GitHub Actions workflows you have been granted", Long: workflowLong},
}
