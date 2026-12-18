package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const hostedPackage = "github.com/ethpandaops/panda/pkg/hosted"

var productPackages = []string{"pkg/server", "pkg/app", "pkg/config"}

var mentionsHosted = regexp.MustCompile(`(?i)hosted`)

const (
	hostedConfigField = "Hosted"
	listenersFile     = "listeners.go"
)

type finding struct {
	pos  token.Position
	what string
}

func modeChecks(t *testing.T, dir string) []finding {
	t.Helper()

	fset := token.NewFileSet()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var found []finding

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}

		report := func(n ast.Node, what string) {
			found = append(found, finding{fset.Position(n.Pos()), what})
		}

		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == hostedPackage || strings.HasPrefix(path, hostedPackage+"/") {
				report(imp, "imports "+path)
			}
		}

		declared := map[*ast.Ident]bool{}
		tags := map[*ast.BasicLit]bool{}
		assigned := map[*ast.SelectorExpr]bool{}

		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ImportSpec:
				return false
			case *ast.Field:
				for _, name := range n.Names {
					declared[name] = true

					if yamlKey(n.Tag) == "hosted" && name.Name != hostedConfigField {
						report(name, "reads the hosted section through the field "+name.Name)
					}
				}

				tags[n.Tag] = true
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok {
						assigned[sel] = true
					}
				}
			case *ast.BasicLit:
				if !tags[n] && n.Kind == token.STRING && mentionsHosted.MatchString(n.Value) {
					report(n, "names hosted in "+n.Value)
				}
			case *ast.SelectorExpr:
				if name != listenersFile && readsListeners(n) && !assigned[n] {
					report(n, "asks which listeners run outside "+listenersFile)
				}
			case *ast.Ident:
				switch {
				case declared[n]:
				case mentionsHosted.MatchString(n.Name):
					report(n, "refers to "+n.Name)
				case n.Name == "OperatorAddress":
					report(n, "refers to OperatorAddress")
				}
			}

			return true
		})
	}

	return found
}

func yamlKey(tag *ast.BasicLit) string {
	if tag == nil {
		return ""
	}

	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return ""
	}

	key, _, _ := strings.Cut(reflect.StructTag(raw).Get("yaml"), ",")

	return key
}

func readsListeners(sel *ast.SelectorExpr) bool {
	if sel.Sel.Name == "listeners" {
		return true
	}

	if sel.Sel.Name != "Public" && sel.Sel.Name != "Trusted" {
		return false
	}

	x, ok := sel.X.(*ast.Ident)

	return ok && x.Name == "listeners"
}

func TestProductCodeNeverAsksWhetherItIsHosted(t *testing.T) {
	t.Parallel()

	for _, pkg := range productPackages {
		for _, f := range modeChecks(t, filepath.Join("..", "..", pkg)) {
			t.Errorf("%s: %s; decide listeners and credentials in cmd/server/cmd and inject them", f.pos, f.what)
		}
	}
}

func TestTheGateFindsModeChecks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("server.go", `package server

import (
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/hosted/hostedtest"
)

type Config struct {
	Hosted   struct{} `+"`yaml:\"hosted\"`"+`
	Identity struct{} `+"`yaml:\"hosted,omitempty\"`"+`
	Server   struct {
		OperatorAddress string
	}
}

type service struct {
	listeners Listeners
}

func mode(c Config, isHosted bool) bool {
	_ = hostedtest.DatabaseEnv
	_ = hosted.New

	return isHosted || c.Hosted == struct{}{}
}

func (s *service) asks(c Config, listeners Listeners) bool {
	s.listeners = listeners

	return s.listeners.Public != nil || listeners.Trusted != nil || c.Server.OperatorAddress != "" || c.Has("Hosted")
}
`)
	write("listeners.go", `package server

func (s *service) bound() bool {
	return s.listeners.Public != nil
}
`)
	write("server_test.go", `package server

var hostedOnly = true
`)

	var got []string
	for _, f := range modeChecks(t, dir) {
		got = append(got, f.what)
	}

	want := []string{
		"imports " + hostedPackage,
		"imports " + hostedPackage + "/hostedtest",
		"reads the hosted section through the field Identity",
		"refers to hostedtest",
		"refers to hosted",
		"refers to isHosted",
		"refers to Hosted",
		"asks which listeners run outside listeners.go",
		"asks which listeners run outside listeners.go",
		"refers to OperatorAddress",
		`names hosted in "Hosted"`,
	}

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
