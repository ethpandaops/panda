---
name: Compose panda Queries in pandas
description: >-
  Turn panda ClickHouse queries into a pandas analysis: the subprocess wrapper
  that reads TabSeparatedWithNames output correctly (pd.read_csv(sep="\t"),
  na_values=[r"\N", "nan", "-nan"], quoting=csv.QUOTE_NONE, empty-frame
  guard), cast stringly values before comparing, join two queries or two
  datasources in one session on slot or epoch, and fetch bulk results as
  Parquet handles (--format Parquet) when types and NULLs must survive. Use
  when writing or debugging a python script that calls panda, when numbers
  arrive as strings, NULLs arrive as \N or nan, or a pandas read of panda
  output crashes with EmptyDataError or ParserError.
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

import pandas as pd

def ch(datasource: str, sql: str, *params: str) -> pd.DataFrame:
    cmd = ["panda", "clickhouse", "query", datasource, sql]
    for p in params:
        cmd += ["--param", p]
    out = subprocess.run(cmd, capture_output=True, text=True)
    if out.returncode != 0:
        raise RuntimeError(f"panda failed: {out.stderr.strip()}")
    if not out.stdout.strip():
        # Only headerless formats (FORMAT TabSeparated, TSV) can produce an
        # empty body; see the empty-frame guard below for the common case.
        raise ValueError("empty body — the SQL's FORMAT has no header row")
    df = pd.read_csv(
        io.StringIO(out.stdout),
        sep="\t",
        na_values=[r"\N", "nan", "-nan"],
        keep_default_na=False,
        quoting=csv.QUOTE_NONE,
        dtype_backend="numpy_nullable",
    )
    if df.empty:
        raise ValueError("query matched 0 rows — narrow the filter or check the table")
    return df
```

Why each load-bearing choice, in case a review asks:

- **`sep="\t"`** — piped output is TabSeparatedWithNames: a header row, then one
  line per row, unless the SQL or `--format` selects otherwise.
- **`na_values=[r"\N", "nan", "-nan"], keep_default_na=False`** — ClickHouse
  writes NULL as `\N` and IEEE NaN as `nan`/`-nan`, and values are unquoted.
  `keep_default_na=False` stops pandas' default NA list from eating legitimate
  string values (`NA`, `null`, `None` are in it) — but that also switches off
  its built-in `nan` recognition, which is exactly why `"nan"` and `"-nan"`
  must be listed in `na_values` alongside `r"\N"`. Omit them and a Float64
  column with NaN silently becomes `str`.
- **`quoting=csv.QUOTE_NONE`** — TSV values are unquoted; a value starting
  with `"` otherwise raises `ParserError` in the parser, not in your data.
- **`dtype_backend="numpy_nullable"`** — a `Nullable(UInt64)` column that
  contains any NULL otherwise becomes `float64`, rounding exact 64-bit values
  (gas, wei-scale amounts, large indices); the nullable backend keeps them as
  exact `Int64` with `<NA>`.
- **The empty-frame guard** — TabSeparatedWithNames always sends the header
  row, so a 0-row result is a header-only body: `pd.read_csv` returns a
  silently empty frame (shape `(0, n)`, every column a string dtype), and no
  exception fires unless you check `df.empty` yourself. An empty body
  (0 bytes) happens only with headerless formats, and there `pd.read_csv`
  raises `pandas.errors.EmptyDataError`. Both cases are handled above; decide
  which behavior you actually want when you adapt it. For programmatic
  empties, `panda clickhouse query-raw` wraps the same body as
  `{"columns": [...], "rows": []}` — the columns survive because the header
  row did.

Escaped sequences (`\t`, `\n`, `\'`, `\\`) inside string values arrive
verbatim after the TSV round-trip. When string fidelity matters — hex bytes,
JSON blobs, user-facing text — switch the wire format with `--format
CSVWithNames` (or `FORMAT CSVWithNames` in the SQL) and parse with `sep=","`
and pandas' default quoting: CSV values ARE quoted, so drop
`quoting=csv.QUOTE_NONE` or the quotes corrupt every field. Keep
`na_values=[r"\N", ...]` — CSVWithNames still writes NULL as `\N`.

## Type hygiene: check dtypes, then cast

What crosses each boundary:

- **The TSV wrapper infers numbers.** Integer and float columns arrive as
  `int64`/`float64` (or nullable `Int64` with `dtype_backend`). What stays a
  string: DateTime columns (until `pd.to_datetime`), 128/256-bit integers
  such as `execution_payload_base_fee_per_gas`, and any column holding a
  value `read_csv` could not parse.
- **`-o json` and `query-raw` deliver every cell as a string** — numbers and
  NULLs alike (`"4595712"`, `"\\N"`). Cast before comparing: `pd.to_numeric`,
  and `errors="coerce"` when a column can hold unparseable values.
- **pandas 3 string columns have dtype `str`** (pandas 2 shows `object`) —
  check for both when a numeric column should not be one:

```python
# Shape to read as context, not a verbatim command.
df["slot"] = pd.to_numeric(df["slot"])
df["slot_start_date_time"] = pd.to_datetime(df["slot_start_date_time"])
df["gas_used"] = pd.to_numeric(df["gas_used"], errors="coerce")
```

Run `df.dtypes` before any comparison, groupby, merge, or numeric
aggregation; a numeric column showing `str` or `object` is this section's job.

## Joins across queries

Run each query as its own bounded call, then merge in the one pandas session
— this is the composition the wrapper exists for. Pass different datasources
to `ch` to combine data across clusters the same way:

```python
# Shape to read as context, not a verbatim command.
blocks = ch(
    "clickhouse-refined",
    "SELECT slot, slot_start_date_time, execution_payload_gas_used "
    "FROM {network}.fct_block_head FINAL "
    "WHERE slot_start_date_time >= {from_time:DateTime}",
    "from_time=2026-12-16 00:00:00",
)
duties = ch(
    "clickhouse-refined",
    "SELECT slot, entity FROM {network}.fct_block_proposer_entity FINAL "
    "WHERE slot_start_date_time >= {from_time:DateTime}",
    "from_time=2026-12-16 00:00:00",
)
combined = duties.merge(blocks, on="slot", how="left")
```

Cast the join key to the same dtype on both sides first (`pd.to_numeric` on
`slot`): mismatched key dtypes (int64 against str, e.g. one side built from
`-o json`) make `merge` raise `ValueError`, and if both sides hold mixed
Python types in `object` columns it silently drops every match instead. Use
`how="left"` and `fillna()` deliberately: which side is the spine of the
analysis decides which rows must survive. Table semantics matter as much as
the merge: for example, `fct_block_proposer_entity` holds *scheduled* duties —
count executed proposals by joining `fct_block_head` on slot. Read the
"Join two queries in one pandas session" example (search the examples index
for that name) for the worked version.

`{network}` in these queries is a template placeholder — substitute the
network before passing the SQL, or bind it as a parameter with
`{network:Identifier}` and `--param network=<network>`.

## Bulk pulls: Parquet handles

For pulls past a few thousand rows, stop parsing TSV in memory and fetch a
binary handle instead:

```bash
# Shape to read as context — substitute datasource, SQL, and output path.
panda clickhouse query <datasource> "<sql>" --format Parquet > /tmp/an/blocks.parquet
```

`--format` accepts `TabSeparatedWithNames` (the default), `CSVWithNames`,
`JSONEachRow`, `JSONCompactEachRowWithNamesAndTypes`, `ArrowStream`, and
`Parquet`. Parquet preserves types and NULLs — including hash columns, which
the CLI asks the server to deliver as strings — so no `na_values` and no
casting:

```python
# Shape to read as context, not a verbatim command.
blocks = pd.read_parquet("/tmp/an/blocks.parquet")  # needs pyarrow (or fastparquet)
```

`duckdb.read_parquet` reads the same handle without pandas at all. Rules the
flag enforces:

- `--format` cannot combine with `-o json` (alias `--json`), except the
  explicit default `TabSeparatedWithNames`: the JSON printer parses the TSV
  body, binary formats would only confuse it. Redirect stdout to a file.
- The SQL's own `FORMAT` clause wins over `--format` — but under a SQL
  `FORMAT Parquet` the server's defaults write hash columns as untyped
  binary, so prefer `--format` over a FORMAT clause.
- `query-raw` has no `--format`: its JSON envelope is fixed.
- `JSONEachRow` returns typed values — numbers as numbers — which the TSV and
  `-o json` paths cannot; useful when a downstream tool wants NDJSON.
- `ArrowStream` maps DateTime to epoch-seconds `uint32` and reads with
  `pyarrow.ipc.open_stream`; Parquet keeps a UTC timestamp and reads with
  `pd.read_parquet`.

## Error surfaces

panda prints the upstream failure plus a hint line and exits non-zero; the
wrapper's `returncode` check surfaces it. Two errors account for most
composition failures:

- `Unknown expression identifier` — a column that does not exist. Look the
  table up with `panda schema <datasource> <database> <table>` rather than
  guessing column names.
- `force_primary_key` / `INDEX_NOT_USED` — the query does not filter on the
  table's primary/order key (a partition filter bounds work but does not
  always satisfy it). Fix the query shape per
  `runbooks://clickhouse_querying`; do not disable `force_primary_key` on an
  unbounded scan.

One statement per call — the server rejects multi-statement SQL
(`Multi-statements are not allowed`); run several calls instead of chaining
statements with `;` (`runbooks://clickhouse_querying`).

## Self-Check

- Every value compared, grouped, merged, or aggregated has been checked
  against `df.dtypes` and cast where it arrived as a string (`-o json`
  values, DateTime columns, wide integers).
- The wrapper carries `na_values=[r"\N", "nan", "-nan"]`,
  `keep_default_na=False`, `quoting=csv.QUOTE_NONE`, and
  `dtype_backend="numpy_nullable"` — not pandas defaults.
- A 0-row result is handled on purpose: `df.empty` checked after parsing
  (the header row means it is never an empty body), or accepted as an empty
  frame knowingly — never an `EmptyDataError` from an unexpected path.
- Every query is bounded (primary-key filter, `LIMIT`) per
  `runbooks://clickhouse_querying`; a composition that loops over queries never
  loops over unbounded ones.
- Bulk pulls past a few thousand rows go through `--format Parquet`, not TSV
  strings.
