---
name: Compose panda Queries in pandas
description: >-
  Turn panda ClickHouse queries into a pandas analysis: the subprocess wrapper
  that reads TabSeparatedWithNames output correctly (pd.read_csv(sep="\t"),
  na_values=[r"\N", "nan", "-nan"], quoting=csv.QUOTE_NONE, empty-result
  guard), cast stringly values before comparing, join two datasources in one
  session on slot or epoch, and fetch bulk results as Parquet handles
  (--format Parquet) when types and NULLs must survive. Use when writing or
  debugging a python script that calls panda, when numbers arrive as strings,
  NULLs arrive as \N or nan, or a pandas read of panda output crashes with
  EmptyDataError or ParserError.
tags: [pandas, python, composition, tsv, parquet]
triggers:
  - write a python script that runs panda queries
  - pandas read of panda output crashes EmptyDataError
  - numbers arrive as strings in pandas from panda output
  - NULL values as backslash N or nan in a pandas dataframe
  - join two clickhouse queries from different datasources in pandas
  - get parquet or arrow output from panda clickhouse query
prerequisites: [clickhouse-raw, clickhouse-refined]
---

Owns the pandas composition idiom for panda output: the wrapper, type hygiene,
empty-result and error surfaces, and binary handles. For query shape — cluster
choice, partition keys, bounding results — read `runbooks://clickhouse_querying`
first; a composition is only as good as its queries.

## Inputs

Required: the queries to run (each bounded per `runbooks://clickhouse_querying`)
and the analysis to perform on their combined result.
Preferred: the join key (usually `slot` or `epoch`) and the datasources involved.

## Output

A python script that runs panda as a subprocess, parses its output correctly,
and leaves typed pandas objects ready for analysis.

## The wrapper

Wrap the CLI once and route every query through it. This is the canonical
pandas contract for panda output — copy it verbatim, then adapt the query:

```python
# Verbatim starter — a command to execute, not a sketch.
import csv, io, subprocess

def ch(sql: str, *params: str) -> "pd.DataFrame":
    cmd = ["panda", "clickhouse", "query", "<datasource>", sql]
    for p in params:
        cmd += ["--param", p]
    out = subprocess.run(cmd, capture_output=True, text=True)
    if out.returncode != 0:
        raise RuntimeError(f"panda failed: {out.stderr.strip()}")
    if not out.stdout.strip():
        raise ValueError("empty result — the query matched 0 rows")
    return pd.read_csv(
        io.StringIO(out.stdout),
        sep="\t",
        na_values=[r"\N", "nan", "-nan"],
        keep_default_na=False,
        quoting=csv.QUOTE_NONE,
    )
```

Why each load-bearing choice, in case a review asks:

- **`sep="\t"`** — piped output is TabSeparatedWithNames: a header row, then one
  line per row, unless the SQL or `--format` selects otherwise.
- **`na_values=[r"\N", "nan", "-nan"], keep_default_na=False`** — NULL arrives
  as `\N` and IEEE NaN as `nan`/`-nan`, and values are unquoted, so default
  pandas NA detection misses them: `\N` lands as a literal string and Float64
  `nan` columns silently become `str`. This pair fixes both; the trade-off is
  that a String column holding the literal text `nan` also parses as NaN.
- **`quoting=csv.QUOTE_NONE`** — values are unquoted; a value starting with `"`
  otherwise raises `ParserError` in the parser, not in your data.
- **The empty guard** — a 0-row result is an empty body, and `pd.read_csv`
  raises `pandas.errors.EmptyDataError` on it. Decide explicitly whether an
  empty result is an error or a zero, and raise or return an empty frame with
  the right columns. For programmatic empties, `panda clickhouse query-raw`
  returns `{"columns": [...], "rows": []}` instead of an empty body.

Escaped sequences (`\t`, `\n`, `\\`) inside string values arrive verbatim after
the TSV round-trip. When string fidelity matters — hex bytes, JSON blobs,
user-facing text — add `FORMAT CSVWithNames` to the SQL and parse with
`sep=","` instead.

## Type hygiene: cast before you compare

Every value that crosses the TSV or `-o json` boundary arrives as a string,
including numbers and NULLs. Comparing strings compares lexicographic order:
`"100" > "99"` is False. Cast before comparing:

```python
# Shape to read as context, not a verbatim command.
df["slot"] = pd.to_numeric(df["slot"])
df["slot_start_date_time"] = pd.to_datetime(df["slot_start_date_time"])
df["gas_used"] = pd.to_numeric(df["gas_used"], errors="coerce")
```

`pd.to_numeric(..., errors="coerce")` turns unparseable values into NaN —
prefer it over a hard cast when a column can legitimately hold NULLs that
survived as strings. Check `df.dtypes` before any comparison, groupby, or
numeric aggregation; if a numeric column is `object`, this section is why.

## Joins across datasources

Run each datasource as its own bounded query, then merge in the one pandas
session — this is the composition the wrapper exists for:

```python
# Shape to read as context, not a verbatim command.
blocks = ch(
    "SELECT slot, slot_start_date_time, gas_used "
    "FROM {network}.fct_block_head FINAL "
    "WHERE slot_start_date_time >= {from_time:DateTime}",
    "from_time=2026-12-16 00:00:00",
)
duties = ch(
    "SELECT slot, entity FROM {network}.fct_block_proposer_entity FINAL "
    "WHERE slot_start_date_time >= {from_time:DateTime}",
    "from_time=2026-12-16 00:00:00",
)
combined = duties.merge(blocks, on="slot", how="left")
```

Cast the join key to the same dtype on both sides first (`pd.to_numeric` on
`slot`), or the merge silently produces zero matches. Use `how="left"` and
`fillna()` deliberately: which side is the spine of the analysis decides which
rows must survive. Table semantics matter as much as the merge: for example,
`fct_block_proposer_entity` holds *scheduled* duties — count executed
proposals by joining `fct_block_head` on slot, as the indexed examples do.
Search the examples index for "proposer share join" for that worked query.

## Bulk pulls: Parquet handles

For pulls past a few thousand rows, stop parsing TSV in memory and fetch a
binary handle instead:

```
panda clickhouse query <datasource> "<sql>" --format Parquet > /tmp/an/blocks.parquet
```

`--format` accepts `TabSeparatedWithNames` (the default), `CSVWithNames`,
`JSONEachRow`, `JSONCompactEachRowWithNamesAndTypes`, `ArrowStream`, and
`Parquet`. Parquet preserves types and NULLs, so no `na_values` and no casting:

```python
# Shape to read as context, not a verbatim command.
blocks = pd.read_parquet("/tmp/an/blocks.parquet")
```

`duckdb.read_parquet` reads the same handle. Rules the flag enforces:

- `--format` cannot combine with `-o json` (alias `--json`): the JSON printer
  parses the TSV body, binary formats would only confuse it. Redirect stdout
  to a file instead.
- The SQL's own `FORMAT` clause wins over `--format`.
- `query-raw` has no `--format`: its JSON envelope is fixed.
- `JSONEachRow` returns typed values — numbers as numbers — which the TSV and
  `-o json` paths cannot; useful when a downstream tool wants NDJSON.

## Error surfaces

panda prints the upstream failure plus a hint line and exits non-zero; the
wrapper's `returncode` check surfaces it. Two errors account for most
composition failures:

- `Unknown expression identifier` — a column that does not exist. Look the
  table up with `panda schema <datasource> <database> <table>` rather than
  guessing column names.
- `force_primary_key` / `INDEX_NOT_USED` — the query skipped the partition
  key. Fix the query shape per `runbooks://clickhouse_querying`; do not
  disable `force_primary_key` on an unbounded scan.

One statement per call — the server rejects multi-statement SQL
(`Multi-statements are not allowed`). Run several calls, not chained
statements.

## Self-Check

- Every value compared, grouped, or aggregated has been cast out of its string
  arrival form (`df.dtypes` says so).
- The wrapper carries `na_values=[r"\N", "nan", "-nan"]`,
  `keep_default_na=False`, and `quoting=csv.QUOTE_NONE` — not pandas defaults.
- An empty result is handled on purpose: raised, or returned as a typed empty
  frame — never an `EmptyDataError` from `pd.read_csv`.
- Every query is bounded (partition-key filter, `LIMIT`) per
  `runbooks://clickhouse_querying`; a composition that loops over queries never
  loops over unbounded ones.
- Bulk pulls past a few thousand rows go through `--format Parquet`, not TSV
  strings.
