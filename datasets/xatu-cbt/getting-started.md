CBT-transformed, pre-aggregated tables.

Every table here is built by the CBT pipeline and only contains what the
pipeline has processed so far — coverage is not all-of-history and differs per
table and network.

- **Check coverage first:** before querying any table — and always before
  concluding data is missing or scanning for MIN/MAX timestamps — get its
  processed range from the pipeline:
  `panda cbt transformation-coverage {network} --id {network}.<table>` prints the processed
  `(position, interval)` ranges (slot-type positions are unix seconds;
  multiple ranges mean gaps), and
  `panda cbt debug-coverage {network} {network}.<table> <position>` explains an
  unprocessed position (dependency bounds, gaps). An empty query result can mean "not yet
  transformed", not "didn't happen".
- **Table syntax:** `FROM {network}.table_name` — there is one database per network (`mainnet`, `holesky`, …), and the database prefix **is** the network filter.
- **Use `FINAL`** to read the merged/deduplicated rows.
- **Always filter the partition column** (usually `slot_start_date_time`) to avoid timeouts.
- **Validator entities:** `dim_validator_attribution` attributes each validator, as of each epoch, to an
  `organisation` (whose staking product holds the stake) and an `operator_organisation` (who runs the
  keys); its current row has `to_epoch IS NULL`, and it only answers queries that filter on
  `validator_index`, so add `validator_index >= 0` to read every validator. The `*_by_entity*` tables
  are keyed by `organisation` and `operator_organisation`; group by `organisation` for one row per
  entity, as `entity` is only an alias of it. An unattributed validator's organisation is NULL in
  `fct_block_proposer_entity`, empty in `dim_validator_attribution` and `fct_block_graffiti`, and
  `unknown` in the `*_by_entity*` tables. Do not use `dim_node` or `ethseer_validator_entity` for
  entities. The attribution includes Stakalytics data (pintail.xyz/staking, CC BY 4.0): credit it
  wherever you show results built on it.
- **Canonical vs head:** finalized data (no reorgs, for historical analysis) vs a `_head` variant (may reorg, for real-time monitoring). Some finalized tables carry a `_canonical` suffix, but blocks do not — for blocks the finalized table is `fct_block` (it keeps orphaned rows via a `status` column, so there is no `fct_block_canonical`) vs `fct_block_head`.
