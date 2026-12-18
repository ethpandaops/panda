package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	annotationPlaceholder = "panda/placeholder"
	annotationHolder      = "panda/holder"
	annotationCatalog     = "panda/catalog"
)

var reservedCommandNames = []string{"help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd}

type graftedChild struct {
	parent, child *cobra.Command
}

type catalogState struct {
	catalog *catalog.Catalog
	entries map[string]catalog.Entry
	err     error
	added   []graftedChild
	byOp    map[string][]*cobra.Command
	dropped int
}

var grafted catalogState

func ungraftCatalog() {
	for i := len(grafted.added) - 1; i >= 0; i-- {
		grafted.added[i].parent.RemoveCommand(grafted.added[i].child)
	}

	grafted = catalogState{}
}

func holder(cmd *cobra.Command) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}

	cmd.Annotations[annotationHolder] = "true"

	return cmd
}

func isHolder(cmd *cobra.Command) bool {
	return cmd.Annotations[annotationHolder] != ""
}

func isCatalogMade(cmd *cobra.Command) bool {
	return cmd.Annotations[annotationCatalog] != ""
}

func mayAttach(root, parent *cobra.Command) bool {
	return parent == root || isHolder(parent) || isCatalogMade(parent)
}

func pathKey(path []string) string {
	return strings.Join(path, " ")
}

func (s *catalogState) add(parent, child *cobra.Command) {
	parent.AddCommand(child)
	s.added = append(s.added, graftedChild{parent, child})
}

func nameTaken(parent *cobra.Command, name string) bool {
	if slices.Contains(reservedCommandNames, name) {
		return true
	}

	for _, sibling := range parent.Commands() {
		if sibling.Name() == name || slices.Contains(sibling.Aliases, name) {
			return true
		}
	}

	return false
}

func childNamed(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name && c.Annotations[annotationPlaceholder] == "" {
			return c
		}
	}

	return nil
}

func freeAliases(parent *cobra.Command, aliases []string) []string {
	var free []string

	for _, alias := range aliases {
		if !nameTaken(parent, alias) {
			free = append(free, alias)
		}
	}

	return free
}

var sectionGroups = map[string]string{
	catalog.SectionWorkflow:  groupWorkflow,
	catalog.SectionDiscovery: groupDiscovery,
	catalog.SectionDirect:    groupDirect,
	catalog.SectionSetup:     groupSetup,
}

type variant struct {
	entry catalog.Entry
	cmd   catalog.Command
}

func graftCatalog(root *cobra.Command, c catalog.Catalog) {
	ungraftCatalog()

	grafted.catalog = &c
	grafted.entries = map[string]catalog.Entry{}
	grafted.byOp = map[string][]*cobra.Command{}

	for _, e := range c.Operations {
		if err := catalog.CheckEntry(e); err != nil {
			log.WithError(err).Debugf("Leaving out catalog operation %q", catalog.Sanitize(e.ID))

			grafted.dropped += len(e.Commands)

			continue
		}

		grafted.entries[e.ID] = e
	}

	groups := map[string]catalog.Group{}

	for _, g := range c.Groups {
		if err := catalog.CheckGroup(g, grafted.entries); err == nil {
			groups[pathKey(g.Path)] = g
		}
	}

	leaves := map[string][]variant{}

	for _, e := range c.Operations {
		if _, ok := grafted.entries[e.ID]; !ok {
			continue
		}

		for _, cmd := range e.Commands {
			if err := catalog.CheckCommand(e, cmd, grafted.entries); err != nil {
				log.WithError(err).Debugf("Leaving out catalog command %q", catalog.Sanitize(pathKey(cmd.Path)))

				grafted.dropped++

				continue
			}

			leaves[pathKey(cmd.Path)] = append(leaves[pathKey(cmd.Path)], variant{e, cmd})
		}
	}

	keys := make([]string, 0, len(leaves))
	for key := range leaves {
		keys = append(keys, key)
	}

	slices.SortFunc(keys, func(a, b string) int {
		if d := len(strings.Fields(a)) - len(strings.Fields(b)); d != 0 {
			return d
		}

		return strings.Compare(a, b)
	})

	attached := map[string]*cobra.Command{}

	for _, key := range keys {
		variants := leaves[key]
		if !consistentVariants(variants) {
			log.Debugf("Leaving out catalog command %q, whose variants conflict", catalog.Sanitize(key))

			grafted.dropped += len(variants)

			continue
		}

		path := variants[0].cmd.Path

		parent := root
		for i := 1; i < len(path) && parent != nil; i++ {
			parent = ensureGroup(root, parent, path[:i], groups)
		}

		if parent != nil {
			attached[key] = attachLeaf(root, parent, path, groups[key], variants)
		}
	}

	for _, e := range c.Operations {
		for _, command := range e.Commands {
			if cmd := attached[pathKey(command.Path)]; cmd != nil && slices.ContainsFunc(leaves[pathKey(command.Path)], func(v variant) bool { return v.entry.ID == e.ID }) {
				grafted.byOp[e.ID] = append(grafted.byOp[e.ID], cmd)
			}
		}
	}
}

func consistentVariants(variants []variant) bool {
	defaults := 0
	whens := map[string]bool{}

	for _, v := range variants {
		switch {
		case v.cmd.When == "":
			defaults++
		case whens[v.cmd.When]:
			return false
		}

		whens[v.cmd.When] = true
	}

	return defaults == 1 && (len(variants) > 1 || variants[0].cmd.When == "")
}

func ensureGroup(root, parent *cobra.Command, path []string, groups map[string]catalog.Group) *cobra.Command {
	word := path[len(path)-1]
	g := groups[pathKey(path)]

	if arg, ok := catalog.Placeholder(word); ok {
		for _, c := range parent.Commands() {
			if c.Annotations[annotationPlaceholder] != "" {
				if c.Annotations[annotationPlaceholder] == arg {
					return c
				}

				return nil
			}
		}

		if !isCatalogMade(parent) || parent.Runnable() {
			return nil
		}

		level := &cobra.Command{
			Use:         word,
			Short:       "Run " + parent.Name() + " commands on this " + arg,
			Hidden:      true,
			Annotations: map[string]string{annotationPlaceholder: arg, annotationCatalog: "true"},
			RunE: func(cmd *cobra.Command, args []string) error {
				if len(args) > 0 {
					return fmt.Errorf("unknown %s command %q; list them with panda %s --help", cmd.Parent().Name(), args[0], cmd.Parent().Name())
				}

				return cmd.Help()
			},
		}

		parent.RunE = func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("name the %s first: panda %s <%s> %s", arg, cmd.Name(), arg, strings.Join(args, " "))
			}

			return cmd.Help()
		}

		grafted.add(parent, level)

		return level
	}

	if existing := childNamed(parent, word); existing != nil {
		switch {
		case isCatalogMade(existing):
			return existing
		case isHolder(existing):
			return existing
		default:
			return nil
		}
	}

	if !mayAttach(root, parent) || nameTaken(parent, word) {
		return nil
	}

	group := &cobra.Command{
		Use:         word,
		Short:       catalog.Sanitize(g.Short),
		Long:        catalog.Sanitize(g.Long),
		Aliases:     freeAliases(parent, g.Aliases),
		Annotations: map[string]string{annotationCatalog: "true"},
	}

	if parent == root {
		group.GroupID = sectionGroups[g.Section]
	}

	if g.Complete != nil {
		complete := completeFrom(g.Complete)
		group.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}

			return complete(cmd, args, toComplete)
		}
	}

	grafted.add(parent, group)

	return group
}

func attachLeaf(root, parent *cobra.Command, path []string, g catalog.Group, variants []variant) *cobra.Command {
	word := path[len(path)-1]

	cmd := childNamed(parent, word)

	switch {
	case cmd != nil && (!isCatalogMade(cmd) || cmd.Runnable()):
		return nil
	case cmd == nil:
		if !mayAttach(root, parent) || nameTaken(parent, word) {
			return nil
		}

		cmd = &cobra.Command{Use: word, Annotations: map[string]string{annotationCatalog: "true"}}
		grafted.add(parent, cmd)
	}

	def := defaultVariant(variants)

	cmd.Use = word + usageSynopsis(variants)
	cmd.Aliases = append(cmd.Aliases, freeAliases(parent, def.cmd.Aliases)...)
	cmd.Short = catalog.Sanitize(def.cmd.Short)

	switch {
	case def.cmd.Long != "":
		cmd.Long = catalog.Sanitize(def.cmd.Long)
	case g.Long != "":
		cmd.Long = catalog.Sanitize(g.Long)
	}

	if section := cmp.Or(def.cmd.Section, g.Section); parent == root {
		cmd.GroupID = sectionGroups[section]
	}

	values := registerFlags(cmd, variants)

	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 && cmd.HasSubCommands() {
			return nil
		}

		minimum, maximum := positionalRange(variants)
		if maximum < 0 {
			return cobra.MinimumNArgs(minimum)(cmd, args)
		}

		return argsBetween(minimum, maximum)(cmd, args)
	}

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runCatalogCommand(cmd, args, variants, values)
	}

	cmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		for _, v := range variants {
			if len(args) < len(v.cmd.Positional) && v.cmd.Positional[len(args)].Complete != nil {
				return completeFrom(v.cmd.Positional[len(args)].Complete)(cmd, args, "")
			}
		}

		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	return cmd
}

func defaultVariant(variants []variant) variant {
	for _, v := range variants {
		if v.cmd.When == "" {
			return v
		}
	}

	return variants[0]
}

func requiredPositionals(c catalog.Command) int {
	n := 0

	for _, p := range c.Positional {
		if !p.Optional {
			n++
		}
	}

	return n
}

func positionalRange(variants []variant) (int, int) {
	minimum, maximum := -1, 0

	for _, v := range variants {
		if n := requiredPositionals(v.cmd); minimum < 0 || n < minimum {
			minimum = n
		}

		if len(v.cmd.Positional) > 0 && v.cmd.Positional[len(v.cmd.Positional)-1].Variadic {
			maximum = -1
		} else if maximum >= 0 && len(v.cmd.Positional) > maximum {
			maximum = len(v.cmd.Positional)
		}
	}

	return max(minimum, 0), maximum
}

func usageSynopsis(variants []variant) string {
	def := defaultVariant(variants)
	longest := def.cmd

	for _, v := range variants {
		if len(v.cmd.Positional) > len(longest.Positional) {
			longest = v.cmd
		}
	}

	required := requiredPositionals(def.cmd)

	var b strings.Builder

	for i, p := range longest.Positional {
		name := catalog.FlagName(p.Arg)

		switch {
		case p.Variadic:
			fmt.Fprintf(&b, " <%s>...", name)
		case p.Optional || i >= required:
			fmt.Fprintf(&b, " [%s]", name)
		default:
			fmt.Fprintf(&b, " <%s>", name)
		}
	}

	return b.String()
}

type flagKind int

const (
	flagArg flagKind = iota
	flagSwitch
	flagOption
)

type flagSpec struct {
	name, usage, arg string
	kind             flagKind
	typ, items       string
	pairs            bool
	enum             []string
}

func argSchema(e catalog.Entry) map[string]catalog.Arg {
	schema := make(map[string]catalog.Arg, len(e.Args))
	for _, a := range e.Args {
		schema[a.Name] = a
	}

	return schema
}

func pathArgs(c catalog.Command) []string {
	var args []string

	for _, word := range c.Path {
		if arg, ok := catalog.Placeholder(word); ok {
			args = append(args, arg)
		}
	}

	return args
}

func flagSpecs(v variant) []flagSpec {
	schema := argSchema(v.entry)
	given := map[string]bool{}

	for _, arg := range pathArgs(v.cmd) {
		given[arg] = true
	}

	for _, p := range v.cmd.Positional {
		given[p.Arg] = true
	}

	for name := range v.cmd.Fixed {
		given[name] = true
	}

	var specs []flagSpec

	for _, f := range v.cmd.Flags {
		if f.Arg == "" {
			specs = append(specs, flagSpec{name: f.Name, usage: f.Usage, kind: flagSwitch, typ: "boolean"})

			continue
		}

		given[f.Arg] = true
		arg := schema[f.Arg]

		usage := f.Usage
		if usage == "" {
			usage = arg.Description
		}

		specs = append(specs, flagSpec{name: f.Name, usage: usage, arg: f.Arg, typ: arg.Type, items: arg.Items, pairs: f.Pairs, enum: arg.Enum})
	}

	for _, arg := range v.entry.Args {
		if !given[arg.Name] {
			specs = append(specs, flagSpec{name: catalog.FlagName(arg.Name), usage: arg.Description, arg: arg.Name, typ: arg.Type, items: arg.Items, enum: arg.Enum})
		}
	}

	for _, o := range v.cmd.Options {
		specs = append(specs, flagSpec{name: o.Name, usage: o.Usage, kind: flagOption, typ: o.Type})
	}

	return specs
}

func registerFlags(cmd *cobra.Command, variants []variant) map[string]*catalogValue {
	values := map[string]*catalogValue{}

	for _, v := range variants {
		for _, spec := range flagSpecs(v) {
			if _, done := values[spec.name]; done || cmd.Flags().Lookup(spec.name) != nil || cmd.InheritedFlags().Lookup(spec.name) != nil {
				continue
			}

			value := &catalogValue{typ: spec.typ, items: spec.items, pairs: spec.pairs}
			values[spec.name] = value

			usage := catalog.Sanitize(spec.usage)
			if value.repeated() {
				usage = strings.TrimSpace(usage + " (repeatable)")
			}

			flag := cmd.Flags().VarPF(value, spec.name, "", usage)
			if spec.typ == "boolean" {
				flag.NoOptDefVal = "true"
			}

			if len(spec.enum) > 0 {
				choices := make([]string, len(spec.enum))
				for i, choice := range spec.enum {
					choices[i] = printable(choice)
				}

				_ = cmd.RegisterFlagCompletionFunc(spec.name, cobra.FixedCompletions(choices, cobra.ShellCompDirectiveNoFileComp))
			}
		}
	}

	return values
}

var integerText = regexp.MustCompile(`^-?[0-9]+$`)

type catalogValue struct {
	typ, items string
	pairs      bool
	values     []string
}

func (v *catalogValue) repeated() bool {
	return v.pairs || (v.typ == "array" && slices.Contains([]string{"string", "integer", "number", "boolean"}, v.items))
}

func (v *catalogValue) Set(s string) error {
	check := v.typ
	if v.repeated() {
		check = v.items
	}

	if v.pairs {
		if key, _, ok := strings.Cut(s, "="); !ok || key == "" {
			return fmt.Errorf("expected key=value, got %q", s)
		}
	} else if _, err := convertWord(check, s); err != nil {
		return err
	}

	if !v.repeated() {
		v.values = v.values[:0]
	}

	v.values = append(v.values, s)

	return nil
}

func (v *catalogValue) String() string {
	return strings.Join(v.values, ",")
}

func (v *catalogValue) Type() string {
	switch {
	case v.repeated():
		return "stringArray"
	case v.typ == "integer":
		return "int"
	case v.typ == "number":
		return "float64"
	case v.typ == "boolean":
		return "bool"
	default:
		return "string"
	}
}

func decodeJSONValue(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}

	if decoder.More() {
		return nil, errors.New("more than one JSON value")
	}

	return value, nil
}

func convertWord(typ, text string) (any, error) {
	switch typ {
	case "", "string":
		return text, nil
	case "integer":
		if !integerText.MatchString(text) {
			return nil, fmt.Errorf("must be an integer, got %q", text)
		}

		return json.Number(text), nil
	case "number":
		if _, err := strconv.ParseFloat(text, 64); err != nil {
			return nil, fmt.Errorf("must be a number, got %q", text)
		}

		return json.Number(text), nil
	case "boolean":
		b, err := strconv.ParseBool(text)
		if err != nil {
			return nil, fmt.Errorf("must be true or false, got %q", text)
		}

		return b, nil
	case "any":
		if value, err := decodeJSONValue(text); err == nil {
			return value, nil
		}

		return text, nil
	default:
		value, err := decodeJSONValue(text)
		if err != nil {
			return nil, fmt.Errorf("must be JSON: %w", err)
		}

		if _, isList := value.([]any); typ == "array" && !isList {
			return nil, fmt.Errorf("must be a JSON array, got %s", text)
		}

		if _, isObject := value.(map[string]any); typ == "object" && !isObject {
			return nil, fmt.Errorf("must be a JSON object, got %s", text)
		}

		return value, nil
	}
}

func (v *catalogValue) value() (any, error) {
	switch {
	case v.pairs:
		pairs := make(map[string]any, len(v.values))

		for _, kv := range v.values {
			key, value, _ := strings.Cut(kv, "=")
			pairs[key] = value
		}

		return pairs, nil
	case v.repeated():
		items := make([]any, 0, len(v.values))

		for _, text := range v.values {
			item, err := convertWord(v.items, text)
			if err != nil {
				return nil, err
			}

			items = append(items, item)
		}

		return items, nil
	case len(v.values) == 0:
		return nil, nil
	default:
		return convertWord(v.typ, v.values[0])
	}
}

func selectVariant(cmd *cobra.Command, args []string, variants []variant) variant {
	for _, v := range variants {
		if v.cmd.When == "" {
			continue
		}

		if f := cmd.Flags().Lookup(v.cmd.When); f != nil && f.Changed && f.Value.String() != "false" {
			return v
		}

		for i, p := range v.cmd.Positional {
			if p.Arg == v.cmd.When && len(args) > i {
				return v
			}
		}
	}

	return defaultVariant(variants)
}

func commandWords(cmd *cobra.Command) string {
	var words []string

	for c := cmd; c.HasParent(); c = c.Parent() {
		words = append([]string{c.Name()}, words...)
	}

	return "panda " + strings.Join(words, " ")
}

func catalogArgs(cmd *cobra.Command, args []string, variants []variant, v variant, values map[string]*catalogValue) (map[string]any, map[string]any, error) {
	if err := checkPositionals(cmd, args, v.cmd); err != nil {
		return nil, nil, err
	}

	specs := map[string]flagSpec{}
	for _, spec := range flagSpecs(v) {
		specs[spec.name] = spec
	}

	selectors := map[string]bool{}
	for _, other := range variants {
		selectors[other.cmd.When] = true
	}

	var unused error

	cmd.Flags().Visit(func(f *pflag.Flag) {
		if _, ours := values[f.Name]; ours && unused == nil {
			if _, applies := specs[f.Name]; !applies && !selectors[f.Name] {
				unused = fmt.Errorf("--%s does not apply to %s as you ran it", f.Name, commandWords(cmd))
			}
		}
	})

	if unused != nil {
		return nil, nil, unused
	}

	sent := map[string]any{}
	options := map[string]any{}

	for p := cmd.Parent(); p != nil; p = p.Parent() {
		if arg := p.Annotations[annotationPlaceholder]; arg != "" {
			sent[arg] = p.Name()
		}
	}

	schema := argSchema(v.entry)

	for i, p := range v.cmd.Positional {
		if i >= len(args) {
			break
		}

		arg := schema[p.Arg]

		if p.Variadic {
			items := make([]any, 0, len(args)-i)

			for _, word := range args[i:] {
				item, err := convertWord(arg.Items, word)
				if err != nil {
					return nil, nil, fmt.Errorf("<%s> %w", catalog.FlagName(p.Arg), err)
				}

				items = append(items, item)
			}

			sent[p.Arg] = items

			break
		}

		value, err := convertWord(arg.Type, args[i])
		if err != nil {
			return nil, nil, fmt.Errorf("<%s> %w", catalog.FlagName(p.Arg), err)
		}

		sent[p.Arg] = value
	}

	for name, raw := range v.cmd.Fixed {
		value, err := decodeJSONValue(string(raw))
		if err != nil {
			return nil, nil, fmt.Errorf("the catalog fixes %s to a value panda cannot read: %w", name, err)
		}

		sent[name] = value
	}

	for name, spec := range specs {
		f := cmd.Flags().Lookup(name)
		if f == nil || !f.Changed || values[name] == nil {
			continue
		}

		value, err := values[name].value()
		if err != nil {
			return nil, nil, fmt.Errorf("--%s %w", name, err)
		}

		switch spec.kind {
		case flagArg:
			sent[spec.arg] = value
		case flagOption:
			options[name] = optionValue(value)
		case flagSwitch:
		}
	}

	return sent, options, nil
}

func optionValue(value any) any {
	if n, ok := value.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return i
		}
	}

	return value
}

func checkPositionals(cmd *cobra.Command, args []string, c catalog.Command) error {
	required := requiredPositionals(c)

	if len(c.Positional) > 0 && c.Positional[len(c.Positional)-1].Variadic {
		return cobra.MinimumNArgs(required)(cmd, args)
	}

	return argsBetween(required, len(c.Positional))(cmd, args)
}

func argsBetween(minimum, maximum int) cobra.PositionalArgs {
	if minimum == maximum {
		return cobra.ExactArgs(minimum)
	}

	return cobra.RangeArgs(minimum, maximum)
}

func runCatalogCommand(cmd *cobra.Command, args []string, variants []variant, values map[string]*catalogValue) error {
	v := selectVariant(cmd, args, variants)

	if len(args) == 0 && cmd.HasSubCommands() && requiredPositionals(v.cmd) > 0 {
		return cmd.Help()
	}

	sent, options, err := catalogArgs(cmd, args, variants, v, values)
	if err != nil {
		return err
	}

	if err := catalog.ValidateArgs(v.entry.Args, sent); err != nil {
		return err
	}

	answer, err := runOperation(commandContext(cmd), v.entry.ID, sent)
	if err != nil {
		if hint, _ := catalog.Expand(v.cmd.Hint, hintData(sent, err)); strings.TrimSpace(hint) != "" {
			return fmt.Errorf("%w\n\n  hint: %s", err, strings.TrimSpace(hint))
		}

		return err
	}

	return v.cmd.Render.Print(answer, stdoutOutput(options))
}

func hintData(sent map[string]any, err error) map[string]any {
	failure := map[string]any{"message": err.Error()}

	var failed *apiError
	if errors.As(err, &failed) {
		failure["status"] = int64(failed.Status)
		failure["message"] = failed.Message

		if answer, decodeErr := catalog.Decode(failed.Body); decodeErr == nil {
			failure["answer"] = answer
		}
	}

	return map[string]any{"args": sent, "error": failure}
}

func runOperation(ctx context.Context, id string, args map[string]any) (catalog.Answer, error) {
	body, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		return catalog.Answer{}, fmt.Errorf("encoding %s arguments: %w", id, err)
	}

	data, status, header, err := serverDo(ctx, http.MethodPost, "/api/v2/operations/"+id, bytes.NewReader(body), nil,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return catalog.Answer{}, err
	}

	if status < 200 || status >= 300 {
		return catalog.Answer{}, decodeAPIError(status, data)
	}

	printNote(header.Get(operations.NoteHeader))

	return catalog.Answer{ContentType: header.Get("Content-Type"), Header: header, Body: data}, nil
}

func completeFrom(from *catalog.Complete) cobra.CompletionFunc {
	return func(cmd *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		sent := map[string]any{}

		for name, raw := range from.Args {
			value, err := decodeJSONValue(string(raw))
			if err != nil {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}

			sent[name] = value
		}

		answer, err := runOperation(commandContext(cmd), from.Operation, sent)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		data, err := catalog.Decode(answer.Body)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		text, err := catalog.Expand(from.Template, data)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		var names []string

		for _, line := range strings.Split(text, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				names = append(names, line)
			}
		}

		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

func printNote(note string) {
	if note != "" {
		fmt.Fprintln(os.Stderr, "note: "+catalog.Sanitize(note))
	}
}

func bindPlaceholders(args []string) {
	if len(args) > 1 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		args = args[1 : len(args)-1]
	}

	if len(args) > 0 && args[0] == "help" {
		args = args[1:]
	}

	for {
		cmd, rest, err := rootCmd.Find(args)
		if err != nil {
			return
		}

		level := placeholderChild(cmd)
		if level == nil {
			return
		}

		name := firstPositionalArg(cmd, rest)
		if name == "" || childNamed(cmd, name) != nil {
			return
		}

		level.Use = name

		if found, _, _ := rootCmd.Find(args); found == cmd {
			return
		}
	}
}

func placeholderChild(cmd *cobra.Command) *cobra.Command {
	for _, c := range cmd.Commands() {
		if c.Annotations[annotationPlaceholder] != "" {
			return c
		}
	}

	return nil
}

func firstPositionalArg(cmd *cobra.Command, args []string) string {
	flags := cmd.InheritedFlags()

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			if i+1 < len(args) {
				return args[i+1]
			}

			return ""
		case strings.HasPrefix(arg, "--"):
			if f := flags.Lookup(strings.TrimPrefix(arg, "--")); f != nil && f.NoOptDefVal == "" {
				i++
			}
		case strings.HasPrefix(arg, "-"):
			if f := flags.ShorthandLookup(strings.TrimPrefix(arg, "-")); len(arg) == 2 && f != nil && f.NoOptDefVal == "" {
				i++
			}
		default:
			return arg
		}
	}

	return ""
}
