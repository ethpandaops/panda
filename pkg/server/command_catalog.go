package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/commands"
	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) commandCatalog(caller *authority) (catalog.Catalog, error) {
	registry, err := s.operationRegistry()
	if err != nil {
		return catalog.Catalog{}, err
	}

	var offered []operations.Declaration

	for _, d := range registry.Declarations() {
		if caller.offers(d.Definition) {
			d.Args = caller.narrowedArgs(d.Definition, d.Args)
			offered = append(offered, d)
		}
	}

	return commands.Catalog(offered), nil
}

func (s *service) checkCommandCatalog() error {
	c, err := s.commandCatalog(s.operatorAuthority())
	if err != nil {
		return err
	}

	return catalog.Check(c)
}

func (s *service) handleCommandCatalog(w http.ResponseWriter, r *http.Request) {
	caller, ok := authorityFrom(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, errNoAuthority.Error())

		return
	}

	c, err := s.commandCatalog(caller)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())

		return
	}

	body, err := json.Marshal(c)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "encoding the catalog: "+err.Error())

		return
	}

	sum := sha256.Sum256(body)
	etag := fmt.Sprintf(`"%s"`, hex.EncodeToString(sum[:16]))

	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Vary", "Authorization")

	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func matchesETag(ifNoneMatch, etag string) bool {
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		if c := strings.TrimPrefix(strings.TrimSpace(candidate), "W/"); c == etag || c == "*" {
			return true
		}
	}

	return false
}
