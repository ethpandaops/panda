package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/proxy"
)

func getCatalog(t *testing.T, handler http.Handler, etag string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/v2/catalog", nil)
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)

	return rec
}

func decodeCatalog(t *testing.T, rec *httptest.ResponseRecorder) catalog.Catalog {
	t.Helper()

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var c catalog.Catalog
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &c))

	return c
}

func catalogIDs(c catalog.Catalog) []string {
	ids := make([]string, 0, len(c.Operations))
	for _, e := range c.Operations {
		ids = append(ids, e.ID)
	}

	slices.Sort(ids)

	return ids
}

func TestTheTrustedCatalogListsEveryOperationWithItsCommands(t *testing.T) {
	svc := parityService(t, &parityUpstream{}, false)
	handler := refuseWebPages(testTrustedListener(svc))(trustedRouter(svc))

	c := decodeCatalog(t, getCatalog(t, handler, ""))

	assert.Equal(t, catalog.Format, c.Format)
	assert.Equal(t, parityOperationIDs(t, svc), catalogIDs(c), "the person running the server is offered every operation")
	require.NoError(t, catalog.Check(c))
}

func TestAConnectionsCatalogListsExactlyWhatSearchOffersIt(t *testing.T) {
	svc := parityService(t, &parityUpstream{}, true)
	all := parityOperationIDs(t, svc)

	grants := parityPartialGrants(t, svc)
	grants["nothing"] = grant.Permissions{}
	grants["everything"] = grant.Permissions{
		AllData:   true,
		Workflows: []string{"deploy"},
		Features:  []string{proxy.FeatureEthNode, proxy.FeatureFaucet, proxy.FeatureUploads, "spamoor", "assertoor", "upgradoor"},
	}

	for name, perms := range grants {
		handler := publicTestHandler(svc, asTestConnection(testConnection(svc, perms, nil)))

		rec := getCatalog(t, handler, "")
		c := decodeCatalog(t, rec)

		search := httptest.NewRequest(http.MethodGet, "/api/v2/search?q="+url.QueryEscape(strings.Join(all, ",")), nil)
		found := httptest.NewRecorder()
		handler.ServeHTTP(found, search)
		require.Equal(t, http.StatusOK, found.Code, name)

		var offered struct {
			Operations []struct {
				ID   string        `json:"id"`
				Args []catalog.Arg `json:"args"`
			} `json:"operations"`
		}
		require.NoError(t, json.Unmarshal(found.Body.Bytes(), &offered), name)

		var searched []string

		for _, op := range offered.Operations {
			searched = append(searched, op.ID)

			entry := c.Operations[slices.IndexFunc(c.Operations, func(e catalog.Entry) bool { return e.ID == op.ID })]
			for _, arg := range op.Args {
				i := slices.IndexFunc(entry.Args, func(a catalog.Arg) bool { return a.Name == arg.Name })
				require.GreaterOrEqual(t, i, 0, "%s: %s.%s", name, op.ID, arg.Name)
				assert.Equal(t, arg.Enum, entry.Args[i].Enum, "%s: %s.%s offers the values search offers", name, op.ID, arg.Name)
			}
		}

		slices.Sort(searched)

		if len(searched) == 0 {
			searched = []string{}
		}

		assert.Equal(t, searched, catalogIDs(c), name)
		require.NoError(t, catalog.Check(c), name)
	}
}

func TestTheCatalogNarrowsDatasourcesToTheConnectionsGrant(t *testing.T) {
	svc := parityService(t, &parityUpstream{}, true)
	handler := publicTestHandler(svc, asTestConnection(testConnection(svc, grant.Permissions{Datasources: []string{"clickhouse/xatu"}}, nil)))

	c := decodeCatalog(t, getCatalog(t, handler, ""))

	i := slices.IndexFunc(c.Operations, func(e catalog.Entry) bool { return e.ID == "clickhouse.query" })
	require.GreaterOrEqual(t, i, 0)

	j := slices.IndexFunc(c.Operations[i].Args, func(a catalog.Arg) bool { return a.Name == "datasource" })
	require.GreaterOrEqual(t, j, 0)
	assert.Equal(t, []string{"xatu"}, c.Operations[i].Args[j].Enum)

	assert.NotContains(t, catalogIDs(c), "prometheus.query")
	assert.NotContains(t, catalogIDs(c), "evm.faucet_start")
}

func TestTheCatalogAnswersNotModifiedForItsETag(t *testing.T) {
	svc := parityService(t, &parityUpstream{}, true)
	narrow := publicTestHandler(svc, asTestConnection(testConnection(svc, grant.Permissions{Datasources: []string{"clickhouse/xatu"}}, nil)))
	wide := publicTestHandler(svc, asTestConnection(testConnection(svc, grant.Permissions{AllData: true}, nil)))

	first := getCatalog(t, narrow, "")
	require.Equal(t, http.StatusOK, first.Code)

	etag := first.Header().Get("ETag")
	require.NotEmpty(t, etag)
	assert.Equal(t, "private, no-cache", first.Header().Get("Cache-Control"))
	assert.Contains(t, first.Header().Get("Vary"), "Authorization")

	again := getCatalog(t, narrow, etag)
	assert.Equal(t, http.StatusNotModified, again.Code)
	assert.Empty(t, again.Body.Bytes())
	assert.Equal(t, etag, again.Header().Get("ETag"))

	stale := getCatalog(t, narrow, `"stale"`)
	assert.Equal(t, http.StatusOK, stale.Code)
	assert.Equal(t, first.Body.String(), stale.Body.String())

	star := getCatalog(t, narrow, "*")
	assert.Equal(t, http.StatusOK, star.Code, "a client that cached an ETag of * gets the catalog again")

	other := getCatalog(t, wide, etag)
	require.Equal(t, http.StatusOK, other.Code, "another grant's catalog differs, so its ETag does not match")
	assert.NotEqual(t, etag, other.Header().Get("ETag"))
}

func TestTheCatalogNeedsAConnection(t *testing.T) {
	svc := parityService(t, &parityUpstream{}, true)
	handler := publicTestHandler(svc, passThrough)

	rec := getCatalog(t, handler, "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}
