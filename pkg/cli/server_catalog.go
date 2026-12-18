package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const catalogPath = "/api/v2/catalog"

type catalogMissingError struct{ url string }

func (e *catalogMissingError) Error() string {
	return fmt.Sprintf("the panda server at %s does not publish its commands at %s, so it is older than this panda; "+
		"upgrade the server: run 'panda upgrade' if panda runs it for you, or ask whoever runs it", e.url, catalogPath)
}

type catalogFormatError struct {
	url, format string
}

func (e *catalogFormatError) Error() string {
	return fmt.Sprintf("the panda server at %s publishes its commands in catalog format %q, which this panda (format %s) does not read; run 'panda upgrade'",
		e.url, catalog.Sanitize(e.format), catalog.Format)
}

type cachedCatalog struct {
	Server  string          `json:"server"`
	ETag    string          `json:"etag"`
	Catalog json.RawMessage `json:"catalog"`
}

func catalogCachePath(serverURL string) string {
	sum := sha256.Sum256([]byte(serverURL))

	return filepath.Join(configpath.DefaultConfigDir(), "catalogs", hex.EncodeToString(sum[:16])+".json")
}

func readCachedCatalog(serverURL string) (*cachedCatalog, catalog.Catalog, bool) {
	data, err := os.ReadFile(catalogCachePath(serverURL))
	if err != nil {
		return nil, catalog.Catalog{}, false
	}

	var cached cachedCatalog
	if json.Unmarshal(data, &cached) != nil || cached.Server != serverURL {
		return nil, catalog.Catalog{}, false
	}

	c, err := decodeCatalog(serverURL, cached.Catalog)
	if err != nil {
		return nil, catalog.Catalog{}, false
	}

	return &cached, c, true
}

func writeCachedCatalog(serverURL, etag string, body []byte) error {
	path := catalogCachePath(serverURL)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	data, err := json.Marshal(cachedCatalog{Server: serverURL, ETag: etag, Catalog: body})
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".catalog-*")
	if err != nil {
		return err
	}

	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}

func decodeCatalog(serverURL string, body []byte) (catalog.Catalog, error) {
	var c catalog.Catalog
	if err := json.Unmarshal(body, &c); err != nil {
		return c, fmt.Errorf("the panda server at %s sent a command catalog panda cannot read: %w", serverURL, err)
	}

	if major, err := catalog.MajorOf(c.Format); err != nil || major != catalog.Major {
		return c, &catalogFormatError{url: serverURL, format: c.Format}
	}

	return c, nil
}

func loadCatalog(ctx context.Context, cached bool) (catalog.Catalog, error) {
	target, err := loadServerTarget()
	if err != nil {
		return catalog.Catalog{}, err
	}

	previous, current, ok := readCachedCatalog(target.url)
	if ok && cached {
		return current, nil
	}

	headers := map[string]string{}
	if ok && previous.ETag != "" {
		headers["If-None-Match"] = previous.ETag
	}

	data, status, header, err := serverDo(ctx, http.MethodGet, catalogPath, nil, nil, headers)

	var unreachable *serverUnreachableError

	switch {
	case err != nil && ok && errors.As(err, &unreachable):
		return current, nil
	case err != nil:
		return catalog.Catalog{}, err
	case status == http.StatusNotModified && ok:
		return current, nil
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return catalog.Catalog{}, &catalogMissingError{url: target.url}
	case status != http.StatusOK:
		return catalog.Catalog{}, decodeAPIError(status, data)
	}

	c, err := decodeCatalog(target.url, data)
	if err != nil {
		return c, err
	}

	if err := writeCachedCatalog(target.url, header.Get("ETag"), data); err != nil {
		log.WithError(err).Debug("Could not cache the server's command catalog")
	}

	return c, nil
}
