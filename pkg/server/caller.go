package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

const (
	callerViewTTL        = 15 * time.Second
	callerViewMaxEntries = 10_000
)

// callerView is what one caller can reach: every datasource each proxy lists
// for them, and which proxy owns it. The first proxy listing a datasource
// owns it.
type callerView struct {
	datasources []types.DatasourceInfo
	owners      map[string]proxy.Service
}

func (v *callerView) owner(datasourceType, name string) (proxy.Service, bool) {
	owner, ok := v.owners[datasourceType+"/"+name]

	return owner, ok
}

func (v *callerView) ofType(datasourceType string) []types.DatasourceInfo {
	var infos []types.DatasourceInfo

	for _, info := range v.datasources {
		if info.Type == datasourceType {
			infos = append(infos, info)
		}
	}

	return infos
}

type callerViewEntry struct {
	view    *callerView
	expires time.Time
}

type callerViews struct {
	mu      sync.Mutex
	entries map[string]callerViewEntry
	fetches singleflight.Group
}

// callerKey identifies whose view a request needs. An agent's view depends on
// what its person granted, so a change of grant is a different view.
func callerKey(ctx context.Context) string {
	if c, ok := hosted.CallerFrom(ctx); ok && c != nil {
		perm, _ := json.Marshal(c.Permissions)

		return "grant:" + c.GrantID + ":" + string(perm)
	}

	return "local"
}

// view returns what the caller of ctx can reach, asking each proxy as the
// caller at most once per callerViewTTL.
func (s *service) view(ctx context.Context) (*callerView, error) {
	key := callerKey(ctx)
	now := time.Now()

	s.views.mu.Lock()
	entry, ok := s.views.entries[key]
	s.views.mu.Unlock()

	if ok && now.Before(entry.expires) {
		return entry.view, nil
	}

	result, err, _ := s.views.fetches.Do(key, func() (any, error) {
		view, err := s.fetchView(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}

		s.views.mu.Lock()
		defer s.views.mu.Unlock()

		if s.views.entries == nil || len(s.views.entries) >= callerViewMaxEntries {
			s.views.entries = make(map[string]callerViewEntry)
		}

		s.views.entries[key] = callerViewEntry{view: view, expires: time.Now().Add(callerViewTTL)}

		return view, nil
	})
	if err != nil {
		return nil, err
	}

	return result.(*callerView), nil
}

func (s *service) fetchView(ctx context.Context) (*callerView, error) {
	view := &callerView{owners: make(map[string]proxy.Service)}

	var errs []error

	for _, route := range s.proxyRoutes() {
		data, status, _, err := s.proxyRequestWithService(ctx, route.Client, http.MethodGet, "/datasources", nil, nil)
		if err == nil && status != http.StatusOK {
			err = fmt.Errorf("listing datasources failed (%d): %s", status, strings.TrimSpace(string(data)))
		}

		var listed proxy.DatasourcesResponse
		if err == nil {
			err = json.Unmarshal(data, &listed)
		}

		if err != nil {
			errs = append(errs, fmt.Errorf("proxy %q: %w", route.Name, err))

			continue
		}

		for _, info := range listed.All(route.Name) {
			key := info.Type + "/" + info.Name
			if _, taken := view.owners[key]; taken {
				continue
			}

			view.owners[key] = route.Client
			view.datasources = append(view.datasources, info)
		}
	}

	if len(view.datasources) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return view, nil
}

func (s *service) proxyRoutes() []proxy.ClientRoute {
	if router, ok := s.proxyService.(proxy.Router); ok {
		return router.Routes()
	}

	if client, ok := s.proxyService.(proxy.Client); ok {
		return []proxy.ClientRoute{{Name: "primary", Client: client}}
	}

	return nil
}

// callerDatasources lists every datasource the caller of ctx can reach.
func (s *service) callerDatasources(ctx context.Context) ([]types.DatasourceInfo, error) {
	view, err := s.view(ctx)
	if err != nil {
		return nil, err
	}

	return view.datasources, nil
}

// callerClickHouseQuery runs SQL on a ClickHouse datasource as the caller of
// ctx.
func (s *service) callerClickHouseQuery(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error) {
	body, status, _, err := s.proxyDatasourceRequest(
		ctx,
		"clickhouse",
		datasource,
		http.MethodPost,
		"/clickhouse/?"+params.Encode(),
		strings.NewReader(sql),
		http.Header{
			handlers.DatasourceHeader: []string{datasource},
			"Content-Type":            []string{"text/plain"},
		},
	)
	if err != nil {
		return nil, err
	}

	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("query failed (%d): %s", status, strings.TrimSpace(string(body)))
	}

	return body, nil
}
