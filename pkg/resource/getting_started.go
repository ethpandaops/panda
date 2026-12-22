package resource

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"
)

const gettingStartedGuide = `# Getting Started Guide

Every query runs through the ` + "`panda`" + ` CLI. MCP clients can search and read
resources here, then run the commands below in a shell.

## Preferred Workflow

Use the narrowest command that fits the question:

- **One SQL answer**: ` + "`panda clickhouse query <datasource> \"<SQL>\"`" + `
- **One PromQL answer**: ` + "`panda prometheus query <datasource> \"<promql>\"`" + `
- **Protocol constants or spec definitions**: ` + "`panda search consensus-specs \"<topic>\"`" + `
- **Explorers and nodes**: ` + "`panda dora`" + `, ` + "`panda forky`" + `, ` + "`panda ethnode`" + `, ` + "`panda tracoor`" + `
- **Sharing a file**: ` + "`panda upload <file>`" + `

Add ` + "`-o json`" + ` for output you can process further.

Do not guess command names, table names, columns, or query syntax. Search
examples and runbooks first, then adapt a matching pattern. Search examples
name the target datasource for SQL snippets. Read the dataset guide first when
an example names a dataset.

### Quick Start

` + "```" + `
panda datasets
panda search examples "<topic>"
panda clickhouse query <Target> "<SQL from the example, adjusted for the question>"
` + "```" + `

### Several queries in one script

Run each query with ` + "`-o json`" + ` and join the rows in your own code. ` + "`data`" + ` is a
list of objects, numbers are JSON numbers, and ` + "`--param`" + ` fills ` + "`{name:Type}`" + `:

` + "```python" + `
import json, subprocess

def query(sql, **params):
    args = ["panda", "clickhouse", "query", "<Target>", sql, "-o", "json"]
    args += [f"--param={name}={value}" for name, value in params.items()]
    return json.loads(subprocess.run(args, check=True, capture_output=True, text=True).stdout)["data"]

blocks = query("SELECT slot, proposer_index FROM <table> WHERE slot >= {start:UInt64} LIMIT 100", start=15900000)
` + "```" + `

## Discovering Data

- ` + "`panda datasets`" + ` — datasets in this deployment and where they live
- ` + "`panda datasets <name>`" + ` — **read before querying a dataset**: required syntax rules and placement
- ` + "`panda datasources`" + ` — connections and the datasets each one holds
- ` + "`panda networks`" + ` — live Cartographoor network/devnet ids; use ` + "`panda networks --devnets-only`" + ` for active devnets only
- ` + "`panda schema`" + ` — live ClickHouse schemas

## Discovering Commands

Run ` + "`panda --help`" + ` to see all available commands.
Run ` + "`panda resources`" + ` to list available data resources.
Run ` + "`panda <command> --help`" + ` for details on any command.

## Finding Examples and Procedures

Before writing a query from scratch, search for prior art:

- ` + "`panda search examples \"<topic>\"`" + ` — query snippets
- ` + "`panda search runbooks \"<topic>\"`" + ` — investigation procedures
- ` + "`panda search eips \"<topic>\"`" + ` — EIP specifications
- ` + "`panda search consensus-specs \"<topic>\"`" + ` — consensus-spec constants and documents
- ` + "`panda search \"<topic>\"`" + ` — search everything at once

Runbooks codify how to debug specific scenarios end-to-end (which datasources to query, which fields to filter on, common pitfalls). For anything non-trivial, start with a runbook search instead of probing raw tables.
`

func RegisterGettingStartedResources(log logrus.FieldLogger, reg Registry) {
	reg.RegisterStatic(StaticResource{
		Resource: mcp.NewResource(
			"panda://getting-started",
			"Getting Started Guide",
			mcp.WithResourceDescription("Essential guide for querying data - read this first!"),
			mcp.WithMIMEType("text/markdown"),
			mcp.WithAnnotations([]mcp.Role{mcp.RoleAssistant}, 1.0, ""),
		),
		Handler: func(_ context.Context, _ string) (string, error) {
			return gettingStartedGuide, nil
		},
	})

	log.WithField("resource", "getting_started").Debug("Registered getting-started resource")
}
