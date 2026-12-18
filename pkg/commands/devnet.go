package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

func devnetRelayHelp() string {
	var services strings.Builder
	for _, svc := range devnet.Services {
		fmt.Fprintf(&services, "  %-36s (panda %s --help)\n", "panda "+svc.Name+" <network> <command>", svc.Name)
	}

	return `The proxy acts as you on the devnet. No devnet cookie or token is needed:
writes need devnet access (granted by the IdP, e.g. the ethPandaOps team);
without it requests run anonymously and only public reads succeed.

Each service has a command for every call in its API spec:
` + services.String() + `
request reaches any other API path of a service.

Paths are the service's own API routes:
  spamoor    /api/spammers, /api/spammer/{id}, /api/spammer/{id}/start|pause, /api/scenarios
  assertoor  /api/v1/tests, /api/v1/test_runs, /api/v1/test_run/{id}/status,
             /api/v1/test_runs/schedule, /api/v1/test_run/{id}/cancel
  upgradoor  /api/v1/public/hosts, /api/v1/rollouts, /api/v1/hosts/{name}, /api/v1/plan,
             /api/v1/settings, /api/v1/actions/resume|pause|abort|roll|hold|unhold|client-policy

Examples:
  panda devnets services
  panda devnets request glamsterdam-devnet-8 spamoor GET /api/spammers
  panda devnets request glamsterdam-devnet-8 spamoor POST /api/spammer/12/pause
  panda devnets request glamsterdam-devnet-8 assertoor POST /api/v1/test_runs/schedule \
    --data '{"test_id": "deploy-eip8282-contracts"}'
  panda devnets request pq-devnet-2 upgradoor GET /api/v1/rollouts
  panda devnets request pq-devnet-2 upgradoor POST /api/v1/actions/resume \
    --data '{"rollout": "<id from /api/v1/rollouts>", "reason": "roll the memory fix"}'
  panda devnets request pq-devnet-2 upgradoor POST /api/v1/actions/client-policy \
    --data '{"client": "prysm", "kind": "cl", "policy": "auto", "reason": "prysm rolls by itself"}'`
}

func devnetNetworks(service string) *catalog.Complete {
	filter := "{{.name}}\n"
	if service != "" {
		filter = `{{if index .services "` + service + `"}}{{.name}}` + "\n{{end}}"
	}

	return &catalog.Complete{Operation: operations.DevnetListNetworks.ID, Template: "{{range .networks}}" + filter + "{{end}}"}
}

func devnetCommands() map[string][]*spec {
	help := devnetRelayHelp()

	return map[string][]*spec{
		operations.DevnetListNetworks.ID: {
			run("devnets services", "List active devnets running spamoor, assertoor or upgradoor, and whether the proxy relays them").
				long("List active devnets running spamoor, assertoor or upgradoor.\n\n" + help).
				template(`{{if not .networks}}No active networks run spamoor, assertoor or upgradoor.
{{else}}{{range .networks}}{{$network := .name}}{{range $name, $svc := .services}}{{printf "%-28s %-10s %-58s" $network $name $svc.url}} {{if $svc.relayed}}relayed{{else}}read-only (not relayed for you){{end}}
{{end}}{{end}}{{end}}`),
		},
		operations.DevnetRequest.ID: {
			run("devnets request", "Call a spamoor, assertoor or upgradoor API path on a devnet through the proxy").
				args("network", "service", "method", "path").
				long("Call a spamoor, assertoor or upgradoor API path on a devnet through the proxy.\n\n"+help).
				flag("data", "body", "JSON request body").
				pairs("query", "query", "query parameter key=value; repeatable").
				complete("network", devnetNetworks("")).
				json(),
		},
		operations.DevnetToken.ID: {
			run("devnets token", "Print your short-lived devnet token, to call the devnet's APIs directly").args("network").long(`
Print a bearer token the devnet's authenticatoor minted for you, to call any
service it protects (upgradoor, spamoor, assertoor and other devnet tooling)
directly, as Authorization: Bearer <token>. It works on that devnet only, is
short-lived (the devnet sets how long; -o json shows when it expires), and
unlocks what the devnet's grants give you.

Text output is the token alone, so it can be captured; errors go to stderr.
-o json adds the network, the user it was minted for and its expiry.

The token acts as you: keep it out of logs, chats and shell history.
Needs the devnet-token permission on the proxy, which the operators grant.

Examples:
  TOKEN=$(panda devnets token glamsterdam-devnet-8)
  curl -H "Authorization: Bearer $TOKEN" https://upgradoor.glamsterdam-devnet-8.ethpandaops.io/api/v1/rollouts
  panda devnets token glamsterdam-devnet-8 -o json`).
				complete("network", devnetNetworks("")).
				template(`{{required "the server answered without a devnet token" .token}}` + "\n"),
		},
	}
}

func devnetFlag(p serviceapi.Param) string {
	name := catalog.FlagName(p.Name)
	if slices.Contains(catalog.ReservedFlags, name) {
		return p.In + "-" + name
	}

	return name
}

func devnetServiceCommands() map[string][]*spec {
	all := map[string][]*spec{}

	for _, op := range devnet.Operations() {
		svc, api := op.Service, op.Spec

		s := run(svc.Name+" <network> "+api.Command, api.Summary)

		long := api.Summary + "."
		if api.Description != "" {
			long += "\n\n" + api.Description
		}

		s.long(long + "\n\nExamples:\n  " + api.Usage(svc.Name))

		for _, p := range api.Params {
			if p.In == serviceapi.InPath {
				s.args(p.Name)

				continue
			}

			s.flag(devnetFlag(p), p.Name, strings.TrimSpace(p.Description))
		}

		if api.Table == nil {
			s.json()
		} else {
			cols := make([]string, 0, 2*len(api.Table.Columns))
			for _, c := range api.Table.Columns {
				cols = append(cols, strings.ToUpper(c), `{{default "-" (index . "`+c+`")}}`)
			}

			s.table(catalog.Table{Rows: strings.Join(api.Table.Rows, "."), Empty: "No results.", Columns: columns(cols...)})
		}

		all[op.ID] = append(all[op.ID], s)
	}

	return all
}

func devnetServiceGroups() []catalog.Group {
	groups := make([]catalog.Group, 0, len(devnet.Services))

	for _, svc := range devnet.Services {
		var list strings.Builder
		for _, op := range svc.Operations {
			fmt.Fprintf(&list, "  %-30s %s\n", op.Command, op.Summary)
		}

		groups = append(groups, catalog.Group{
			Path:     []string{svc.Name},
			Section:  catalog.SectionDirect,
			Short:    fmt.Sprintf("Drive %s, the devnet %s, as you", svc.Name, svc.Title),
			Complete: devnetNetworks(svc.Name),
			Long: fmt.Sprintf(`Drive %[1]s, the devnet %[2]s. The proxy acts as you on the devnet:
writes need the devnet's grants; without them requests run anonymously and
only public reads succeed.

Commands:
%[3]s
List devnets running %[1]s with: panda devnets services
Help for one command:            panda %[1]s <network> <command> --help
Any other API path:              panda devnets request <network> %[1]s <method> <path>`, svc.Name, svc.Title, list.String()),
		})
	}

	return groups
}
