// Package catalog is the command catalog a panda server publishes at
// GET /api/v2/catalog, from which the CLI builds its operation commands.
//
// A catalog is data. It names operations, their argument schemas, the
// commands that run them and how their answers print. Nothing in it can make
// the CLI do more than send an operation to the server that published the
// catalog and print the answer: render hints are templates over a fixed set of
// formatters, and everything they print has its control characters removed.
package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

// Format is the catalog format this package writes and reads. A reader
// refuses a catalog whose major version differs from Major; minor versions
// only add fields an older reader may ignore.
const (
	Format = "1.0"
	Major  = 1
)

const (
	EffectRead    = "read"
	EffectTrigger = "trigger"

	ResultJSON  = "json"
	ResultMedia = "media"
)

// Sections group top-level commands in help.
const (
	SectionWorkflow  = "workflow"
	SectionDiscovery = "discovery"
	SectionDirect    = "direct"
	SectionSetup     = "setup"
)

var sections = []string{"", SectionWorkflow, SectionDiscovery, SectionDirect, SectionSetup}

// Catalog lists the operations a caller may run and the commands that run
// them.
type Catalog struct {
	Format     string  `json:"format"`
	Groups     []Group `json:"groups,omitempty"`
	Operations []Entry `json:"operations"`
}

// Group describes a command that only holds other commands, such as
// "panda dora". Complete suggests the word after the group when commands under
// it start with a placeholder, as in "panda spamoor <network> ...".
type Group struct {
	Path     []string  `json:"path"`
	Aliases  []string  `json:"aliases,omitempty"`
	Section  string    `json:"section,omitempty"`
	Short    string    `json:"short"`
	Long     string    `json:"long,omitempty"`
	Complete *Complete `json:"complete,omitempty"`
}

// Entry is one operation: what agents see in search, plus the commands that
// run it. An entry without commands carries the reason in Skip, and runs only
// through panda query or panda trigger.
type Entry struct {
	ID       string    `json:"id"`
	Summary  string    `json:"summary"`
	Effect   string    `json:"effect"`
	Result   string    `json:"result"`
	Args     []Arg     `json:"args"`
	Commands []Command `json:"commands,omitempty"`
	Skip     string    `json:"skip,omitempty"`
}

// Arg is an operation argument; Items names the type of an array's items.
type Arg struct {
	operations.Arg

	Items string `json:"items,omitempty"`
}

// Command is one CLI command that runs the entry's operation.
//
// Path is the command's words after panda; a word written <name> takes the
// argument name at that position, as in "spamoor <network> get-spammers".
// Positional arguments follow the path in order. Every other argument is a
// flag named after it, unless Flags renames it. Fixed arguments are sent
// without being asked for. Options are flags that only the render hint reads.
//
// Hint is a template printed with a failed call. It reads the arguments sent
// at .args and the failure at .error: its .status, .message and, when the
// server answered JSON, the decoded .answer.
//
// Commands of several entries may share a path. Each then names in When the
// positional argument or flag that selects it, except for one default.
type Command struct {
	Path       []string                   `json:"path"`
	Aliases    []string                   `json:"aliases,omitempty"`
	Section    string                     `json:"section,omitempty"`
	Short      string                     `json:"short"`
	Long       string                     `json:"long,omitempty"`
	Positional []Positional               `json:"positional,omitempty"`
	Flags      []Flag                     `json:"flags,omitempty"`
	Options    []Option                   `json:"options,omitempty"`
	Fixed      map[string]json.RawMessage `json:"fixed,omitempty"`
	When       string                     `json:"when,omitempty"`
	Hint       string                     `json:"hint,omitempty"`
	Render     Render                     `json:"render"`
}

// Positional is an argument given by position. A variadic positional is an
// array argument that takes every remaining word.
type Positional struct {
	Arg      string    `json:"arg"`
	Optional bool      `json:"optional,omitempty"`
	Variadic bool      `json:"variadic,omitempty"`
	Complete *Complete `json:"complete,omitempty"`
}

// Flag names the flag for an argument. A flag without Arg is a switch that
// only selects a command through When. Pairs reads an object argument as
// repeated key=value flags instead of one JSON object.
type Flag struct {
	Name  string `json:"name"`
	Arg   string `json:"arg,omitempty"`
	Usage string `json:"usage,omitempty"`
	Pairs bool   `json:"pairs,omitempty"`
}

// Option is a flag the render hint reads with the option formatter and that
// is never sent.
type Option struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Usage string `json:"usage,omitempty"`
}

// Complete suggests values for a positional argument: it runs the read
// operation with Args and offers each line Template prints from its answer.
type Complete struct {
	Operation string                     `json:"operation"`
	Args      map[string]json.RawMessage `json:"args,omitempty"`
	Template  string                     `json:"template"`
}

// MajorOf returns the major version of a format string such as "1.0".
func MajorOf(format string) (int, error) {
	major, _, _ := strings.Cut(format, ".")

	n, err := strconv.Atoi(major)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("catalog format %q is not a version", format)
	}

	return n, nil
}

var (
	wordPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	argPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	idPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_.]+$`)
	argTypes    = []string{"string", "integer", "number", "boolean", "array", "object", "any"}
	optionTypes = []string{"string", "integer", "boolean"}
)

// ReservedFlags are flags every command inherits from panda itself; a catalog
// command may not define them.
var ReservedFlags = []string{"config", "log-level", "output", "json", "help", "version"}

// Placeholder returns the argument a path word such as <network> takes.
func Placeholder(word string) (string, bool) {
	if !strings.HasPrefix(word, "<") || !strings.HasSuffix(word, ">") {
		return "", false
	}

	return word[1 : len(word)-1], true
}

// CheckEntry reports what makes an entry unusable apart from its commands.
func CheckEntry(e Entry) error {
	var errs []error

	if !idPattern.MatchString(e.ID) {
		errs = append(errs, fmt.Errorf("id %q is not an operation id", e.ID))
	}

	if strings.TrimSpace(e.Summary) == "" {
		errs = append(errs, errors.New("no summary"))
	}

	if e.Effect != EffectRead && e.Effect != EffectTrigger {
		errs = append(errs, fmt.Errorf("effect %q is neither read nor trigger", e.Effect))
	}

	if e.Result != ResultJSON && e.Result != ResultMedia {
		errs = append(errs, fmt.Errorf("result %q is neither json nor media", e.Result))
	}

	seen := map[string]bool{}

	for _, arg := range e.Args {
		switch {
		case !argPattern.MatchString(arg.Name):
			errs = append(errs, fmt.Errorf("argument %q has an invalid name", arg.Name))
		case seen[arg.Name]:
			errs = append(errs, fmt.Errorf("argument %s is listed twice", arg.Name))
		case !slices.Contains(argTypes, arg.Type):
			errs = append(errs, fmt.Errorf("argument %s has unknown type %q", arg.Name, arg.Type))
		case arg.Items != "" && (arg.Type != "array" || !slices.Contains(argTypes, arg.Items)):
			errs = append(errs, fmt.Errorf("argument %s has items %q", arg.Name, arg.Items))
		}

		if _, err := compilePattern(arg.Pattern); err != nil {
			errs = append(errs, fmt.Errorf("argument %s: %w", arg.Name, err))
		}

		seen[arg.Name] = true
	}

	return errors.Join(errs...)
}

// CheckCommand reports what makes a command of the entry unusable.
func CheckCommand(e Entry, c Command, entries map[string]Entry) error {
	var errs []error

	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	schema := map[string]Arg{}
	for _, arg := range e.Args {
		schema[arg.Name] = arg
	}

	used := map[string]string{}
	use := func(arg, by string) {
		if _, ok := schema[arg]; !ok {
			add("%s names argument %q, which %s does not take", by, arg, e.ID)

			return
		}

		if other, dup := used[arg]; dup {
			add("argument %s is given by both %s and %s", arg, other, by)
		}

		used[arg] = by
	}

	if len(c.Path) == 0 {
		add("no path")
	}

	for i, word := range c.Path {
		if arg, ok := Placeholder(word); ok && i > 0 && i < len(c.Path)-1 {
			use(arg, "path word "+word)

			continue
		}

		if !wordPattern.MatchString(word) {
			add("path word %q is not a command name", word)
		}
	}

	for _, alias := range c.Aliases {
		if !wordPattern.MatchString(alias) {
			add("alias %q is not a command name", alias)
		}
	}

	if !slices.Contains(sections, c.Section) {
		add("section %q is unknown", c.Section)
	}

	optional := false

	for i, p := range c.Positional {
		use(p.Arg, "positional "+p.Arg)

		switch {
		case optional && !p.Optional:
			add("positional %s is required after an optional one", p.Arg)
		case p.Variadic && (i != len(c.Positional)-1 || schema[p.Arg].Type != "array"):
			add("variadic positional %s must be the last and an array", p.Arg)
		}

		optional = optional || p.Optional

		if p.Complete != nil {
			if err := checkComplete(*p.Complete, entries); err != nil {
				add("positional %s: %v", p.Arg, err)
			}
		}
	}

	flags := map[string]bool{}
	flagName := func(name string) {
		switch {
		case !wordPattern.MatchString(name):
			add("flag %q is not a flag name", name)
		case slices.Contains(ReservedFlags, name):
			add("flag --%s would shadow panda's own flag", name)
		case flags[name]:
			add("flag --%s is defined twice", name)
		}

		flags[name] = true
	}

	for _, f := range c.Flags {
		flagName(f.Name)

		if f.Arg != "" {
			use(f.Arg, "flag --"+f.Name)
		}

		if f.Pairs && schema[f.Arg].Type != "object" {
			add("flag --%s reads key=value pairs but %s is not an object", f.Name, f.Arg)
		}
	}

	for name := range c.Fixed {
		use(name, "fixed argument")
	}

	for _, arg := range e.Args {
		if _, given := used[arg.Name]; !given {
			flagName(FlagName(arg.Name))
		}
	}

	for _, o := range c.Options {
		flagName(o.Name)

		if !slices.Contains(optionTypes, o.Type) {
			add("option --%s has unknown type %q", o.Name, o.Type)
		}
	}

	if c.When != "" && !flags[c.When] && !slices.ContainsFunc(c.Positional, func(p Positional) bool { return p.Arg == c.When }) {
		add("when %q names neither a flag nor a positional of the command", c.When)
	}

	if _, err := compileTemplate(c.Hint); err != nil {
		add("hint: %v", err)
	}

	if err := c.Render.check(); err != nil {
		add("render: %v", err)
	}

	return errors.Join(errs...)
}

// FlagName is the default flag of an argument: its name with dashes.
func FlagName(arg string) string {
	return strings.ReplaceAll(arg, "_", "-")
}

func checkComplete(c Complete, entries map[string]Entry) error {
	target, ok := entries[c.Operation]
	switch {
	case !ok:
		return fmt.Errorf("completes from %s, which the catalog does not list", c.Operation)
	case target.Effect != EffectRead:
		return fmt.Errorf("completes from %s, which changes something", c.Operation)
	}

	_, err := compileTemplate(c.Template)

	return err
}

// CheckGroup reports what makes a group unusable.
func CheckGroup(g Group, entries map[string]Entry) error {
	var errs []error

	if len(g.Path) == 0 {
		errs = append(errs, errors.New("no path"))
	}

	for _, word := range slices.Concat(g.Path, g.Aliases) {
		if !wordPattern.MatchString(word) {
			errs = append(errs, fmt.Errorf("word %q is not a command name", word))
		}
	}

	if !slices.Contains(sections, g.Section) {
		errs = append(errs, fmt.Errorf("section %q is unknown", g.Section))
	}

	if g.Complete != nil {
		if err := checkComplete(*g.Complete, entries); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// Check reports every problem in a catalog, including entries that have
// neither a command nor a reason to have none. A server publishes only
// catalogs that pass it.
func Check(c Catalog) error {
	var errs []error

	if major, err := MajorOf(c.Format); err != nil || major != Major {
		errs = append(errs, fmt.Errorf("format %q is not %d.x", c.Format, Major))
	}

	entries := map[string]Entry{}

	for _, e := range c.Operations {
		if _, dup := entries[e.ID]; dup {
			errs = append(errs, fmt.Errorf("%s is listed twice", e.ID))
		}

		entries[e.ID] = e
	}

	for _, e := range c.Operations {
		if err := CheckEntry(e); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", e.ID, err))
		}

		if len(e.Commands) == 0 && strings.TrimSpace(e.Skip) == "" {
			errs = append(errs, fmt.Errorf("%s has no command and no reason to have none", e.ID))
		}

		if len(e.Commands) > 0 && e.Skip != "" {
			errs = append(errs, fmt.Errorf("%s has commands and a reason to have none", e.ID))
		}

		for _, cmd := range e.Commands {
			if err := CheckCommand(e, cmd, entries); err != nil {
				errs = append(errs, fmt.Errorf("%s: panda %s: %w", e.ID, strings.Join(cmd.Path, " "), err))
			}
		}
	}

	for _, g := range c.Groups {
		if err := CheckGroup(g, entries); err != nil {
			errs = append(errs, fmt.Errorf("group %s: %w", strings.Join(g.Path, " "), err))
		}
	}

	errs = append(errs, checkShared(c)...)

	return errors.Join(errs...)
}

func checkShared(c Catalog) []error {
	type variant struct {
		id   string
		when string
	}

	byPath := map[string][]variant{}

	for _, e := range c.Operations {
		for _, cmd := range e.Commands {
			key := strings.Join(cmd.Path, " ")
			byPath[key] = append(byPath[key], variant{e.ID, cmd.When})
		}
	}

	var errs []error

	for path, variants := range byPath {
		if len(variants) == 1 {
			if variants[0].when != "" {
				errs = append(errs, fmt.Errorf("panda %s: only one command has the path, so it needs no when", path))
			}

			continue
		}

		defaults, whens := 0, map[string]bool{}

		for _, v := range variants {
			switch {
			case v.when == "":
				defaults++
			case whens[v.when]:
				errs = append(errs, fmt.Errorf("panda %s: two commands are selected by %s", path, v.when))
			}

			whens[v.when] = true
		}

		if defaults != 1 {
			errs = append(errs, fmt.Errorf("panda %s: %d commands share the path, and %d of them is the default instead of one", path, len(variants), defaults))
		}
	}

	return errs
}
