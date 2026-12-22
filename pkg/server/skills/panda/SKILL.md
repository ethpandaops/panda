---
name: panda
description: Answer Ethereum network questions with panda's data. Use when a task needs panda's search, query or trigger tools, for example to find blocks, validators, client behaviour, metrics or devnet health, or to start a workflow.
---

# Using panda

panda has three tools. `search` finds operations and knowledge, `query` runs read operations, and `trigger` runs operations with side effects. Over HTTP, `search` is `GET /api/v2/search?q=` and both `query` and `trigger` are `POST /api/v2/operations/<operation id>` with `{"args": {...}}`. You act with the access of the person you work for, and only within what they granted you.

## Find before you query

1. Call `search` with what you need in plain words, such as "blocks proposed per client" or "missed attestations on a devnet". It returns operation ids with a summary each, plus tested example queries, runbooks, EIPs and spec sections.
2. Call `search` again with the ids you picked, separated by spaces, such as `forky.list_frames tracoor.count_artifacts`. It returns just those operations with their full arguments and what each returns.
3. Start from a returned example query when one fits. Examples name the dataset, table and filters that work.
4. Call `query` with `operation` set to the id and `args` set to its arguments. Answers from upstream services such as Dora arrive unchanged.

To see everything you can do, call `search` with an empty query. It lists every operation your access allows, as id and summary.

## ClickHouse

- Run `datasources.list` to see which datasources you can read and what each holds.
- Read a table's schema before writing SQL: `resources.read` with `clickhouse://tables/<datasource>` lists databases, `clickhouse://tables/<datasource>/<database>` lists tables, and `clickhouse://tables/<datasource>/<database>/<table>` describes one.
- Filter on the table's partition key and on the network, and add `LIMIT`. Unfiltered scans of event tables are slow and can time out.
- For rows a program reads, set `format` to `JSON`: `data` is a list of objects and numbers are JSON numbers with every digit; `meta` has each column's type. Pass values as `parameters`, referenced as `{name:Type}`.
- Aggregate in SQL. Return counts, percentiles and top-N rows, not raw events. A `sum` over `UInt64` wraps silently past 2^64, so sum large values such as gwei or wei with `sum(toUInt128(x))`.
- A result over 60,000 bytes is cut after a whole row, and a second text says how many rows you got. Read more rows a key range at a time.

## Prometheus

List labels with `prometheus.get_labels` and values with `prometheus.get_label_values` before writing PromQL. Use `prometheus.query_range` with a step that keeps the result under a few hundred points.

## Single lookups

For one validator, slot or epoch, use the `dora.*` operations. For spec constants and documents, use `specs.get_constant` and `specs.get_spec`. For network endpoints and forks, use `network.get`.

## Actions

Use `trigger` only for an action the person asked for, such as starting a workflow, a faucet claim or an upload. Follow a workflow with `workflows.run_status` and a faucet claim with `evm.faucet_status`. To upload a file from disk, call `uploads.create` with only `name`, then PUT the file to the `upload_url` it returns.

## When something fails

- "This connection may not ..." means the operation is outside what the person granted you. Tell them what you need; they can change your access. Do not use other datasources to get around it.
- A query error usually names the wrong column or database. Read the schema again rather than guessing.
- Long documents come back as refs. Read one with `resources.read`.
