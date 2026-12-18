// Package commands holds how each operation appears as a CLI command: its
// path, positional arguments, flags and render hint. The server publishes it
// in its catalog; the CLI never compiles it in, and builds its commands from
// the catalog it fetches.
package commands

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

// Declared returns every operation panda declares, hand-written and
// generated, with its schema.
func Declared() []operations.Declaration {
	decls := operations.Declarations()

	for _, op := range devnet.Operations() {
		decls = append(decls, operations.Declaration{Definition: op.Definition, Args: op.Args, Items: op.Items, Media: op.Media})
	}

	slices.SortFunc(decls, func(a, b operations.Declaration) int { return strings.Compare(a.ID, b.ID) })

	return decls
}

// Catalog returns the catalog of decls: each operation with its commands, and
// the groups those commands live in. Completions that read an operation
// outside decls are left out.
func Catalog(decls []operations.Declaration) catalog.Catalog {
	byID := presentations()
	listed := map[string]bool{}

	for _, d := range decls {
		listed[d.ID] = true
	}

	c := catalog.Catalog{Format: catalog.Format, Operations: make([]catalog.Entry, 0, len(decls))}
	paths := map[string]bool{}

	for _, d := range decls {
		entry := catalog.Entry{
			ID:      d.ID,
			Summary: d.Summary,
			Effect:  catalog.EffectRead,
			Result:  catalog.ResultJSON,
			Args:    make([]catalog.Arg, 0, len(d.Args)),
			Skip:    skips[d.ID],
		}

		if d.Effect == operations.Trigger {
			entry.Effect = catalog.EffectTrigger
		}

		if d.Media {
			entry.Result = catalog.ResultMedia
		}

		for _, arg := range d.Args {
			entry.Args = append(entry.Args, catalog.Arg{Arg: arg, Items: d.Items[arg.Name]})
		}

		for _, spec := range byID[d.ID] {
			cmd := spec.build(listed)
			entry.Commands = append(entry.Commands, cmd)

			for i := 1; i < len(cmd.Path); i++ {
				paths[strings.Join(cmd.Path[:i], " ")] = true
			}
		}

		c.Operations = append(c.Operations, entry)
	}

	for _, g := range groups() {
		if paths[strings.Join(g.Path, " ")] {
			if g.Complete != nil && !listed[g.Complete.Operation] {
				g.Complete = nil
			}

			c.Groups = append(c.Groups, g)
		}
	}

	return c
}

var skips = map[string]string{
	operations.EthNodeBeaconPost.ID: "it relays any write to a beacon node for the person operating the server; " +
		"run it with panda trigger ethnode.beacon_post so a write never looks like one of the read commands",
	operations.UploadsCreate.ID:            "panda upload runs it, because it reads the file to upload from disk",
	operations.EVMFaucetStart.ID:           "panda evm faucet runs it, because it starts a claim and then follows it",
	operations.EVMFaucetStatus.ID:          "panda evm faucet and panda evm faucet-status run it, because they follow a claim until it settles",
	operations.WorkflowsDispatch.ID:        "panda workflow run runs it, because it reads inputs from files and can follow the run",
	operations.BlockArchiveDownloadSSZ.ID:  "panda block-archive download runs it, because it can write the bytes to a file",
	operations.EthNodeGetNodeVersion.ID:    "panda ethnode version runs it with ethnode.web3_client_version",
	operations.EthNodeWeb3ClientVersion.ID: "panda ethnode version runs it with ethnode.get_node_version",
}

type spec struct {
	cmd       catalog.Command
	completes map[string]*catalog.Complete
}

func run(path, short string) *spec {
	return &spec{cmd: catalog.Command{Path: strings.Fields(path), Short: short}}
}

func (s *spec) build(listed map[string]bool) catalog.Command {
	cmd := s.cmd
	cmd.Positional = slices.Clone(cmd.Positional)

	for i, p := range cmd.Positional {
		if from := s.completes[p.Arg]; from != nil && listed[from.Operation] {
			cmd.Positional[i].Complete = from
		}
	}

	return cmd
}

func (s *spec) args(names ...string) *spec {
	for _, name := range names {
		p := catalog.Positional{Arg: name}

		if arg, ok := strings.CutSuffix(name, "?"); ok {
			p = catalog.Positional{Arg: arg, Optional: true}
		}

		if arg, ok := strings.CutSuffix(name, "..."); ok {
			p = catalog.Positional{Arg: arg, Variadic: true}
		}

		s.cmd.Positional = append(s.cmd.Positional, p)
	}

	return s
}

func (s *spec) long(text string) *spec {
	s.cmd.Long = strings.TrimSpace(text)

	return s
}

func (s *spec) alias(names ...string) *spec {
	s.cmd.Aliases = append(s.cmd.Aliases, names...)

	return s
}

func (s *spec) section(section string) *spec {
	s.cmd.Section = section

	return s
}

func (s *spec) flag(name, arg, usage string) *spec {
	s.cmd.Flags = append(s.cmd.Flags, catalog.Flag{Name: name, Arg: arg, Usage: usage})

	return s
}

func (s *spec) pairs(name, arg, usage string) *spec {
	s.cmd.Flags = append(s.cmd.Flags, catalog.Flag{Name: name, Arg: arg, Usage: usage, Pairs: true})

	return s
}

func (s *spec) selectedBy(name, usage string) *spec {
	s.cmd.Flags = append(s.cmd.Flags, catalog.Flag{Name: name, Usage: usage})
	s.cmd.When = name

	return s
}

func (s *spec) when(name string) *spec {
	s.cmd.When = name

	return s
}

func (s *spec) fixed(arg string, value any) *spec {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}

	if s.cmd.Fixed == nil {
		s.cmd.Fixed = map[string]json.RawMessage{}
	}

	s.cmd.Fixed[arg] = data

	return s
}

func (s *spec) option(name, typ, usage string) *spec {
	s.cmd.Options = append(s.cmd.Options, catalog.Option{Name: name, Type: typ, Usage: usage})

	return s
}

func (s *spec) hint(template string) *spec {
	s.cmd.Hint = template

	return s
}

func (s *spec) complete(arg string, from *catalog.Complete) *spec {
	if s.completes == nil {
		s.completes = map[string]*catalog.Complete{}
	}

	s.completes[arg] = from

	return s
}

func (s *spec) json() *spec {
	s.cmd.Render = catalog.Render{Kind: catalog.RenderJSON}

	return s
}

func (s *spec) media() *spec {
	s.cmd.Render = catalog.Render{Kind: catalog.RenderMedia}

	return s
}

func (s *spec) template(text string) *spec {
	s.cmd.Render = catalog.Render{Kind: catalog.RenderTemplate, Template: text}

	return s
}

func (s *spec) table(t catalog.Table) *spec {
	s.cmd.Render = catalog.Render{Kind: catalog.RenderTable, Table: &t}

	return s
}

func (s *spec) notes(text string) *spec {
	s.cmd.Render.Notes = text

	return s
}

func columns(pairs ...string) []catalog.Column {
	cols := make([]catalog.Column, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		cols = append(cols, catalog.Column{Header: pairs[i], Value: pairs[i+1]})
	}

	return cols
}

func listNames(operation, list string) *catalog.Complete {
	return &catalog.Complete{Operation: operation, Template: "{{range ." + list + "}}{{.name}}\n{{end}}"}
}

func datasourceNames(typ string) *catalog.Complete {
	return &catalog.Complete{
		Operation: operations.DatasourcesList.ID,
		Args:      map[string]json.RawMessage{"type": json.RawMessage(`"` + typ + `"`)},
		Template:  "{{range .datasources}}{{.name}}\n{{end}}",
	}
}

const (
	linkTemplate = "{{.url}}\n"
	keyValue     = "%s:\t%s\n"
)

func presentations() map[string][]*spec {
	all := map[string][]*spec{}

	for _, module := range []map[string][]*spec{
		datasourceCommands(), networkCommands(), resourceCommands(), specsCommands(),
		clickhouseCommands(), prometheusCommands(), doraCommands(), forkyCommands(),
		tracoorCommands(), blockArchiveCommands(), ethnodeCommands(), cbtCommands(),
		benchmarkoorCommands(), workflowCommands(), devnetCommands(), devnetServiceCommands(),
	} {
		for id, specs := range module {
			all[id] = append(all[id], specs...)
		}
	}

	return all
}

func groups() []catalog.Group {
	all := slices.Concat(moduleGroups, devnetServiceGroups())
	slices.SortStableFunc(all, func(a, b catalog.Group) int { return len(a.Path) - len(b.Path) })

	return all
}
