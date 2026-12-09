package proxy

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ethpandaops/panda/pkg/attribution"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"

	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuditorLogsRequestBodyWhileForwardingFullPayload(t *testing.T) {
	const sql = "SELECT count() FROM beacon_api_eth_v1_events_block WHERE meta_network_name = 'mainnet'"

	tests := []struct {
		name            string
		cfg             AuditConfig
		body            string
		wantField       bool
		wantTruncated   bool
		wantStoredEqual string
	}{
		{
			name:            "captures full request body",
			cfg:             AuditConfig{Enabled: true, LogRequestBody: boolPtr(true)},
			body:            sql,
			wantField:       true,
			wantStoredEqual: sql,
		},
		{
			name:            "enabled by default when unset",
			cfg:             AuditConfig{Enabled: true},
			body:            sql,
			wantField:       true,
			wantStoredEqual: sql,
		},
		{
			name:          "truncates to max_body_bytes",
			cfg:           AuditConfig{Enabled: true, LogRequestBody: boolPtr(true), MaxBodyBytes: 10},
			body:          sql,
			wantField:     true,
			wantTruncated: true,
		},
		{
			name:      "explicitly disabled",
			cfg:       AuditConfig{Enabled: true, LogRequestBody: boolPtr(false)},
			body:      sql,
			wantField: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log, hook := test.NewNullLogger()
			log.SetLevel(logrus.InfoLevel)
			auditor := NewAuditor(log, tt.cfg)

			// Downstream handler must observe the complete, untruncated body.
			var upstream string
			handler := auditor.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				upstream = string(b)
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			handler.ServeHTTP(httptest.NewRecorder(), req)

			assert.Equal(t, tt.body, upstream, "upstream must receive the full body")

			entry := lastAuditEntry(t, hook)
			stored, ok := entry.Data["request_body"]
			assert.Equal(t, tt.wantField, ok, "request_body presence")

			if tt.wantField {
				if tt.wantStoredEqual != "" {
					assert.Equal(t, tt.wantStoredEqual, stored)
				}
				assert.Equal(t, tt.wantTruncated, entry.Data["request_body_truncated"])
			}
		})
	}
}

func TestAuditorCapturesResponseBody(t *testing.T) {
	log, hook := test.NewNullLogger()
	log.SetLevel(logrus.InfoLevel)
	auditor := NewAuditor(log, AuditConfig{Enabled: true, LogResponseBody: true})

	const payload = "row1\trow2\trow3"
	rec := httptest.NewRecorder()
	handler := auditor.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(nil)))

	assert.Equal(t, payload, rec.Body.String(), "client must receive the full response")

	entry := lastAuditEntry(t, hook)
	assert.Equal(t, payload, entry.Data["response_body"])
	assert.Equal(t, false, entry.Data["response_body_truncated"])
}

func boolPtr(b bool) *bool {
	return &b
}

func lastAuditEntry(t *testing.T, hook *test.Hook) *logrus.Entry {
	t.Helper()

	for i := len(hook.Entries) - 1; i >= 0; i-- {
		if hook.Entries[i].Message == "Audit" {
			return &hook.Entries[i]
		}
	}

	t.Fatal("no audit entry emitted")

	return nil
}

func TestAuditorLogsOnBehalfOf(t *testing.T) {
	log, hook := test.NewNullLogger()
	log.SetLevel(logrus.InfoLevel)
	auditor := NewAuditor(log, AuditConfig{Enabled: true})

	handler := auditor.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/clickhouse/", strings.NewReader("SELECT 1"))
	req.Header.Set(attribution.Header, "discord:sam")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	entry := lastAuditEntry(t, hook)
	assert.Equal(t, "discord:sam", entry.Data["on_behalf_of"])

	// Absent header must not produce the field.
	hook.Reset()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/clickhouse/", strings.NewReader("SELECT 1")))

	entry = lastAuditEntry(t, hook)
	_, ok := entry.Data["on_behalf_of"]
	assert.False(t, ok, "on_behalf_of must be omitted when header is absent")
}

func TestAuditorOmitsWorkflowRequestBodies(t *testing.T) {
	log, hook := test.NewNullLogger()
	auditor := NewAuditor(log, AuditConfig{Enabled: true})

	handler := auditor.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/workflows/dispatch", strings.NewReader(`{"inputs":{"token":"secret"}}`))
	handler.ServeHTTP(httptest.NewRecorder(), req)

	entry := lastAuditEntry(t, hook)
	assert.NotContains(t, entry.Data, "request_body")
	assert.Equal(t, "/workflows/dispatch", entry.Data["path"])
}

func TestAuditorRecordsRequestPathOfProxiedRequests(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(upstream.Close)

	host, port, err := net.SplitHostPort(upstream.Listener.Addr().String())
	require.NoError(t, err)
	portNum, err := strconv.Atoi(port)
	require.NoError(t, err)

	everyone := BaseDatasourceConfig{Name: "ds", AllowedOrgs: []string{AllowAllAuthenticated}}
	cfg := ServerConfig{
		Auth:  AuthConfig{Mode: AuthModeNone},
		Audit: AuditConfig{Enabled: true},
		ClickHouse: []ClickHouseClusterConfig{{
			BaseDatasourceConfig: everyone, Host: host, Port: portNum, Username: "u", Password: "p",
		}},
		Prometheus:   []PrometheusInstanceConfig{{BaseDatasourceConfig: everyone, URL: upstream.URL}},
		Benchmarkoor: []BenchmarkoorInstanceConfig{{BaseDatasourceConfig: everyone, URL: upstream.URL}},
	}

	log, hook := test.NewNullLogger()
	log.SetLevel(logrus.InfoLevel)

	srv, err := newServer(log, cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	tests := []struct {
		target, path, datasourceType string
	}{
		{target: "/clickhouse/?query=SELECT+1", path: "/clickhouse/", datasourceType: "clickhouse"},
		{target: "/prometheus/api/v1/query?query=up", path: "/prometheus/api/v1/query", datasourceType: "prometheus"},
		{target: "/benchmarkoor/api/v1/runs", path: "/benchmarkoor/api/v1/runs", datasourceType: "benchmarkoor"},
	}

	for _, tt := range tests {
		t.Run(tt.datasourceType, func(t *testing.T) {
			hook.Reset()

			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			req.Header.Set(handlers.DatasourceHeader, "ds")
			rec := httptest.NewRecorder()
			srv.mux.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			entry := lastAuditEntry(t, hook)
			assert.Equal(t, tt.path, entry.Data["path"])
			assert.Equal(t, tt.datasourceType, entry.Data["datasource_type"])
		})
	}
}
