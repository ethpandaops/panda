package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/commands"
)

func operatorCatalog() catalog.Catalog {
	return commands.Catalog(commands.Declared())
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "panda-cli-test-")
	if err != nil {
		panic(err)
	}

	_ = os.Setenv("XDG_CONFIG_HOME", dir)

	graftCatalog(rootCmd, operatorCatalog())

	code := m.Run()

	_ = os.RemoveAll(dir)

	os.Exit(code)
}

func serveCatalog(w http.ResponseWriter, r *http.Request, c catalog.Catalog) bool {
	if r.URL.Path != catalogPath {
		return false
	}

	body, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}

	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	w.Header().Set("ETag", etag)

	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)

		return true
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)

	return true
}
