package kubectl

import (
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"
)

// Command is a kubectl command line that Parse rebuilt from arguments it knows.
type Command struct {
	args []string
	// Changes reports whether the command can change the cluster or run
	// something in it.
	Changes bool
}

// Args are the arguments to run kubectl with.
func (c Command) Args() []string {
	return slices.Clone(c.args)
}

type flag struct {
	shorthand string
	boolean   bool
}

// knownFlags are the flags Parse lets through. None of them reads or writes a
// local file, picks another server or identity, or opens a port.
var knownFlags = map[string]flag{
	"all-containers":      {boolean: true},
	"all-namespaces":      {shorthand: "A", boolean: true},
	"all-pods":            {boolean: true},
	"api-group":           {},
	"api-version":         {},
	"categories":          {},
	"chunk-size":          {},
	"client":              {boolean: true},
	"container":           {shorthand: "c"},
	"containers":          {boolean: true},
	"dry-run":             {},
	"field-selector":      {},
	"for":                 {},
	"force":               {boolean: true},
	"grace-period":        {},
	"ignore-errors":       {boolean: true},
	"ignore-not-found":    {boolean: true},
	"label-columns":       {shorthand: "L"},
	"limit-bytes":         {},
	"list":                {boolean: true},
	"namespace":           {shorthand: "n"},
	"namespaced":          {boolean: true},
	"no-headers":          {boolean: true},
	"now":                 {boolean: true},
	"output":              {shorthand: "o"},
	"prefix":              {boolean: true},
	"previous":            {shorthand: "p", boolean: true},
	"quiet":               {shorthand: "q", boolean: true},
	"recursive":           {shorthand: "R", boolean: true},
	"revision":            {},
	"selector":            {shorthand: "l"},
	"show-capacity":       {boolean: true},
	"show-events":         {boolean: true},
	"show-kind":           {boolean: true},
	"show-labels":         {boolean: true},
	"show-managed-fields": {boolean: true},
	"since":               {},
	"since-time":          {},
	"sort-by":             {},
	"subresource":         {},
	"sum":                 {boolean: true},
	"tail":                {},
	"timestamps":          {boolean: true},
	"types":               {},
	"verbs":               {},
	"wait":                {boolean: true},
	"watch":               {boolean: true},
}

type verb struct {
	flags   []string
	changes bool
}

var printing = []string{"output", "no-headers", "show-managed-fields", "sort-by"}

var verbs = map[string]verb{
	"get": {flags: append([]string{
		"all-namespaces", "chunk-size", "field-selector", "ignore-not-found", "label-columns", "selector", "show-kind", "show-labels", "subresource",
	}, printing...)},
	"describe": {flags: []string{"all-namespaces", "chunk-size", "selector", "show-events"}},
	"logs": {flags: []string{
		"all-containers", "all-pods", "container", "ignore-errors", "limit-bytes", "prefix", "previous", "selector", "since", "since-time", "tail", "timestamps",
	}},
	"top pod":         {flags: []string{"all-namespaces", "containers", "field-selector", "no-headers", "selector", "sort-by", "sum"}},
	"top node":        {flags: []string{"no-headers", "selector", "show-capacity", "sort-by"}},
	"events":          {flags: []string{"all-namespaces", "chunk-size", "for", "no-headers", "output", "show-managed-fields", "types"}},
	"explain":         {flags: []string{"api-version", "recursive"}},
	"api-resources":   {flags: []string{"api-group", "categories", "namespaced", "no-headers", "output", "sort-by", "verbs"}},
	"api-versions":    {},
	"version":         {flags: []string{"client", "output"}},
	"auth can-i":      {flags: []string{"all-namespaces", "list", "no-headers", "quiet", "subresource"}},
	"auth whoami":     {flags: []string{"output"}},
	"rollout status":  {flags: []string{"revision", "selector", "watch"}},
	"rollout history": {flags: []string{"output", "revision", "selector"}},
	"exec":            {flags: []string{"container", "quiet"}, changes: true},
	"delete": {flags: []string{
		"dry-run", "field-selector", "force", "grace-period", "ignore-not-found", "now", "output", "selector", "wait",
	}, changes: true},
}

var aliases = map[string]string{
	"top pods": "top pod", "top po": "top pod",
	"top nodes": "top node", "top no": "top node",
	"event": "events", "log": "logs",
}

var (
	plainOutputs  = []string{"json", "yaml", "name", "wide"}
	inlineOutputs = []string{"jsonpath=", "jsonpath-as-json=", "go-template=", "custom-columns="}
	execTarget    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9./-]*$`)
)

// Parse checks args, a kubectl command line without kubectl itself, against the
// commands and flags that are safe to run for someone else, and rebuilds it so
// that kubectl reads exactly what was checked.
func Parse(args []string) (Command, error) {
	if len(args) > 0 && args[0] == "kubectl" {
		args = args[1:]
	}

	name, known, rest, err := findVerb(args)
	if err != nil {
		return Command{}, err
	}

	flags := pflag.NewFlagSet(name, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	flags.SortFlags = false

	allowed := append([]string{"namespace"}, known.flags...)
	for _, name := range allowed {
		if f := knownFlags[name]; f.boolean {
			flags.BoolP(name, f.shorthand, false, "")
		} else {
			flags.StringArrayP(name, f.shorthand, nil, "")
		}
	}

	if err := flags.Parse(rest); err != nil {
		return Command{}, fmt.Errorf("kubectl %s: %w; panda allows only %s here", name, err, flagList(allowed))
	}

	rebuilt := strings.Fields(name)

	for _, name := range allowed {
		values, err := flagValues(flags, name)
		if err != nil {
			return Command{}, err
		}

		for _, value := range values {
			rebuilt = append(rebuilt, "--"+name+"="+value)
		}
	}

	if name != "exec" {
		return Command{args: append(append(rebuilt, "--"), flags.Args()...), Changes: known.changes}, nil
	}

	if flags.ArgsLenAtDash() != 1 || flags.NArg() < 2 {
		return Command{}, fmt.Errorf(`kubectl exec takes one pod, then "--", then the command: ["exec", "-n", "NAMESPACE", "POD", "--", "ls", "/"]`)
	}

	if !execTarget.MatchString(flags.Arg(0)) {
		return Command{}, fmt.Errorf("kubectl exec: %q is not a pod or TYPE/NAME", flags.Arg(0))
	}

	rebuilt = append(rebuilt, flags.Arg(0), "--")

	return Command{args: append(rebuilt, flags.Args()[1:]...), Changes: known.changes}, nil
}

func findVerb(args []string) (string, verb, []string, error) {
	for words := min(2, len(args)); words > 0; words-- {
		name := strings.Join(args[:words], " ")
		if alias, ok := aliases[name]; ok {
			name = alias
		}

		if known, ok := verbs[name]; ok {
			return name, known, args[words:], nil
		}
	}

	return "", verb{}, nil, fmt.Errorf("start with one of these kubectl commands: %s", strings.Join(slices.Sorted(maps.Keys(verbs)), ", "))
}

func flagValues(flags *pflag.FlagSet, name string) ([]string, error) {
	if !flags.Changed(name) {
		return nil, nil
	}

	if knownFlags[name].boolean {
		on, err := flags.GetBool(name)

		return []string{strconv.FormatBool(on)}, err
	}

	values, err := flags.GetStringArray(name)
	if err != nil || name != "output" {
		return values, err
	}

	for _, value := range values {
		inline := slices.ContainsFunc(inlineOutputs, func(prefix string) bool { return strings.HasPrefix(value, prefix) })
		if !inline && !slices.Contains(plainOutputs, value) {
			return nil, fmt.Errorf("kubectl -o %q is not allowed; use one of %s, or %s followed by a template",
				value, strings.Join(plainOutputs, ", "), strings.Join(inlineOutputs, ", "))
		}
	}

	return values, nil
}

func flagList(names []string) string {
	list := make([]string, len(names))
	for i, name := range names {
		list[i] = "--" + name
	}

	return strings.Join(list, ", ")
}
