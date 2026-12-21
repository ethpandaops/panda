package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const (
	catalogPath  = "/api/v2/catalog"
	catalogLimit = 8 << 20
)

var (
	catalogTimeout  = 10 * time.Second
	catalogFreshFor = 5 * time.Minute

	quotedETag = regexp.MustCompile(`^(W/)?"[^"]*"$`)
)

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
	checked time.Time
}

func catalogCachePath(serverURL string) string {
	sum := sha256.Sum256([]byte(serverURL))

	return filepath.Join(configpath.DefaultConfigDir(), "catalogs", hex.EncodeToString(sum[:16])+".json")
}

func readCachedCatalog(serverURL string) (*cachedCatalog, catalog.Catalog, bool) {
	path := catalogCachePath(serverURL)

	info, err := os.Stat(path)
	if err != nil || info.Size() > catalogLimit+64<<10 {
		return nil, catalog.Catalog{}, false
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, catalog.Catalog{}, false
	}

	var cached cachedCatalog
	if json.Unmarshal(data, &cached) != nil || cached.Server != serverURL {
		return nil, catalog.Catalog{}, false
	}

	cached.checked = info.ModTime()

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

func forgetCachedCatalog(serverURL string) {
	if err := os.Remove(catalogCachePath(serverURL)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.WithError(err).Debug("Could not remove the cached command catalog")
	}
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

func loadCatalog(ctx context.Context, browsing bool, maxAge time.Duration) (catalog.Catalog, error) {
	target, err := loadServerTarget()
	if err != nil {
		return catalog.Catalog{}, err
	}

	previous, current, ok := readCachedCatalog(target.url)
	if ok && browsing && time.Since(previous.checked) < maxAge {
		return current, nil
	}

	c, err := fetchCatalog(ctx, target.url, previous)

	var unreachable *serverUnreachableError

	switch {
	case err == nil:
		return c, nil
	case errors.Is(err, errCatalogNotModified):
		now := time.Now()
		_ = os.Chtimes(catalogCachePath(target.url), now, now)

		return current, nil
	case ok && (browsing || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &unreachable)):
		log.WithError(err).Debug("Using the cached command catalog")

		return current, nil
	default:
		return catalog.Catalog{}, err
	}
}

var errCatalogNotModified = errors.New("the command catalog has not changed")

func fetchCatalog(ctx context.Context, serverURL string, previous *cachedCatalog) (catalog.Catalog, error) {
	headers := map[string]string{}
	if previous != nil && previous.ETag != "" {
		headers["If-None-Match"] = previous.ETag
	}

	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()

	data, status, header, err := serverDoLimit(ctx, http.MethodGet, catalogPath, nil, nil, headers, catalogLimit)

	switch {
	case err != nil && ctx.Err() != nil:
		return catalog.Catalog{}, fmt.Errorf("the panda server at %s did not send its commands within %s: %w", serverURL, catalogTimeout, errors.Join(err, ctx.Err()))
	case err != nil:
		return catalog.Catalog{}, err
	case status == http.StatusNotModified && previous != nil:
		return catalog.Catalog{}, errCatalogNotModified
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return catalog.Catalog{}, &catalogMissingError{url: serverURL}
	case status != http.StatusOK:
		return catalog.Catalog{}, decodeAPIError(status, data)
	}

	c, err := decodeCatalog(serverURL, data)
	if err != nil {
		return c, err
	}

	etag := header.Get("ETag")
	if !quotedETag.MatchString(etag) {
		etag = ""
	}

	if err := writeCachedCatalog(serverURL, etag, data); err != nil {
		log.WithError(err).Debug("Could not cache the server's command catalog")
	}

	return c, nil
}
