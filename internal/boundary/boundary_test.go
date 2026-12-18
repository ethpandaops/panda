package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const hostedPackage = "github.com/ethpandaops/panda/pkg/hosted"

var productPackages = []string{"pkg/server", "pkg/app", "pkg/config"}

var mentionsHosted = regexp.MustCompile(`(?i)hosted`)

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

		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == hostedPackage || strings.HasPrefix(path, hostedPackage+"/") {
				found = append(found, finding{fset.Position(imp.Pos()), "imports " + path})
			}
		}

		declared := map[*ast.Ident]bool{}

		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ImportSpec:
				return false
			case *ast.Field:
				for _, name := range n.Names {
					declared[name] = true
				}
			case *ast.Ident:
				if !declared[n] && mentionsHosted.MatchString(n.Name) {
					found = append(found, finding{fset.Position(n.Pos()), "refers to " + n.Name})
				}
			}

			return true
		})
	}

	return found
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
	Hosted struct{} `+"`yaml:\"hosted\"`"+`
}

func mode(c Config, isHosted bool) bool {
	_ = hostedtest.DatabaseEnv
	_ = hosted.New

	return isHosted || c.Hosted == struct{}{}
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
		"refers to hostedtest",
		"refers to hosted",
		"refers to isHosted",
		"refers to Hosted",
	}

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
