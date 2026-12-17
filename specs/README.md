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
        grant: spamoor               # the feature a connection's grant must hold; must be the service
        name: SpamoorListSpammers    # optional Go name, when the default collides with another
        media: why                   # optional: pass the answer through, when the service answers what its spec cannot describe
```

Keys under `commands`, `tables`, `exclude` and `typed` are operationIds, or
`METHOD /path` for an operation without one.

## Typed operations

Every operation is listed under `typed` and becomes an `operations.Operation[A, R]` in
`<service>_gen.go`. `A` holds the network and the spec's parameters, with
their names, types, descriptions and enums, so the CLI sends an integer path parameter as a JSON number. `R` comes from the JSON
schema of the success response, with a Go type per named schema, such as
`SpamoorSpammerListEntry`. A property the schema requires is a value with
`required:"true"`; any other is a pointer, slice or map left out when absent,
so a missing field is never read as zero.

The executor relays the request and decodes the answer into `R`. An answer that
is not JSON, is `null`, lacks a required field or shares no field with `R`
fails with 502 instead of passing through. For a trigger, that error says the
service accepted the request, so nobody repeats an action that already ran.
`R` holds only the fields the pinned spec describes: a field a service sends
that its spec lacks, such as one a newer version added, is dropped. Update the
spec to show it. `modules/devnet/testdata/recorded` holds a recorded answer
for every operation, and a test fails when one loses a field or no longer
decodes.

An operation whose spec declares no JSON success response, such as one that
answers text or nothing, or declares several content types, such as JSON and
markdown, becomes an `Operation[A, operations.Media]`: its arguments are typed
and it passes the service's answer through unchanged. So does one whose
`typed` entry sets `media` to the reason its service answers something its
spec cannot describe, such as JSON labelled `text/plain` or fields the spec
lacks; the generator refuses `media` on an operation that has no JSON result.

Its effect comes from `services.yaml`, not from the HTTP method, but a POST,
PUT or DELETE cannot be declared a read. Its grant must be the service's own
feature. When a Go name collides, such as an operation with a schema type or two
types in one response, the generator fails and asks for a `name`. Every
operation must be listed under `typed`: the generator fails on one that is not,
so a call a spec update adds gets an effect and grant before it runs.

## Updating a spec

1. Set `upstream.ref` in `services.yaml` to the new commit.
2. Run `make sync-specs`, add a `typed` entry for any operation it reports as
   not typed, and review the spec and generated diffs.
3. Commit both.

To add a service, the relay must carry it first: add it to
`handlers.DevnetServiceNames` and to the service URLs the server reads from
cartographoor. Then add its spec and an entry in `services.yaml`, and run
`make generate`.
