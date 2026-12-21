# Devnet service specs

panda generates a command and a server operation for every call in these
OpenAPI 3.0 specs. Each command runs on a devnet as you through the proxy's
devnet relay:

```bash
panda upgradoor <network> list-rollouts
panda upgradoor <network> resume --rollout <rollout> --reason "roll the new image"
panda spamoor <network> get-spammer-list
panda assertoor <network> schedule-test-run --test-id <test-id>
```

Agents find the same calls as operations, such as `upgradoor.list_rollouts`,
with `search` and run reads with `query` and writes with `trigger`.

## Files

- `services.yaml` lists the services, where each spec comes from, and the few
  choices a spec cannot make.
- `<service>.openapi.yaml` is the spec. For a service that publishes one,
  `upstream` in `services.yaml` pins it and `make sync-specs` downloads it,
  converting Swagger 2.0 to OpenAPI 3.0, as for spamoor and assertoor.
  upgradoor publishes none, so `upgradoor.openapi.yaml` is written from its
  `pkg/controller/userapi` and kept here until upstream publishes one.
- `make generate` writes `modules/devnet/<service>_gen.go` from them. CI fails
  when those files do not match the specs.

## What is generated

From each operation the generator takes:

- the command name, from the `operationId` in kebab case (`getSpammerList`
  becomes `get-spammer-list`), and the operation id `<service>.<snake case>`;
- the help text, from `summary` and `description`;
- positional arguments from path parameters, and flags from query parameters
  and from the top-level properties of a JSON request body (`startImmediately`
  becomes `--start-immediately`; a property named like a global flag, such as
  `config`, becomes `--body-config`);
- the table `panda` prints, from the list of objects in the success response:
  at its root, under a `data` envelope, as the response object's only list, or
  the list `services.yaml` names.

The generator skips calls the relay cannot carry and says so: paths outside
`/api/`, event streams, binary downloads and non-JSON request bodies. It fails
when a spec and `services.yaml` disagree, so a stale override cannot linger.

## services.yaml

```yaml
services:
  - name: spamoor                    # the relay service and the command name
    title: transaction spammer       # what it is on a devnet
    spec: spamoor.openapi.yaml
    upstream:                        # omit for a spec kept here
      repository: ethpandaops/spamoor
      ref: <commit>
      path: webui/handlers/docs/swagger.yaml
    commands:                        # rename a command whose operationId reads badly,
      postTestRunsSchedule: schedule-test-run   # or name an operation without one
      GET /api/graphs/dashboard: get-graphs-dashboard
    tables:                          # how a table shows the response
      getSpammerList:
        columns: [id, name, scenario, status]   # default: up to six scalar fields
      listRollouts:
        rows: [open]                 # the list, when the response has several
        columns: [id, title, state, policy]
    exclude:                         # leave an operation out, and say why
      <operationId>: why panda leaves it out
    typed:                           # every operation: its effect, grant and Go types
      getSpammerList:
        effect: read                 # read or trigger; a POST, PUT or DELETE is a trigger
        grant: spamoor               # must match the service name
        name: SpamoorListSpammers    # optional Go name to avoid a collision
        media: why                   # optional: pass the answer through, when the service answers what its spec cannot describe
```

Keys under `commands`, `tables`, `exclude` and `typed` are operationIds, or
`METHOD /path` for an operation without one.

## Typed operations

List every operation under `typed` in `services.yaml` with its effect and the
service's own feature grant. The generator rejects missing entries and reads
that use POST, PUT or DELETE. Set `name` to resolve a Go name collision.

The generator writes `operations.Operation[A, R]` in `<service>_gen.go`.
`A` includes the network and preserves parameter names, types, descriptions
and enums. `R` follows the JSON success schema. Required fields carry
`required:"true"`; optional pointers, slices and maps distinguish absent
fields from zero or empty values. Update the spec to expose new fields.
Tests replay `modules/devnet/testdata/recorded` and fail if a response loses
a field or no longer decodes.

Reads return 502 for invalid JSON, `null`, missing or null required fields
or no matching fields. A required object may be empty if all its children are
optional. If a trigger already ran, panda returns whatever decodes
into `R` with a warning on a schema mismatch. If decoding fails, the 502
says the trigger ran so callers know not to retry.

For non-JSON responses or multiple content types, `operations.Media` passes
the response through unchanged. For JSON the spec cannot describe, set
`media` to the reason. The generator rejects this override for non-JSON results.

## Updating a spec

1. Set `upstream.ref` in `services.yaml` to the new commit.
2. Run `make sync-specs`, add a `typed` entry for any operation it reports as
   not typed, and review the spec and generated diffs.
3. Commit both.

To add a service, the relay must carry it first: add it to
`handlers.DevnetServiceNames` and to the service URLs the server reads from
cartographoor. Then add its spec and an entry in `services.yaml`, and run
`make generate`.
