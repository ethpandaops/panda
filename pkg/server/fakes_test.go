package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/mark3labs/mcp-go/client"
	"github.com/sirupsen/logrus"

	blockarchive "github.com/ethpandaops/panda/modules/block_archive"
	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
)

type fakeUpstream struct {
	mu    sync.Mutex
	calls []string
}

func (u *fakeUpstream) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}

	u.mu.Lock()
	u.calls = append(u.calls, fmt.Sprintf("%s %s%s?%s auth=%q delegation=%q body=%s",
		req.Method, req.URL.Host, req.URL.Path, req.URL.RawQuery, req.Header.Get("Authorization"), req.Header.Get(proxy.DelegationHeader), body))
	u.mu.Unlock()

	payload := fakeAnswer
	if strings.HasPrefix(req.URL.Path, "/devnet/token/") {
		payload = `{"token":"eyJ.fake.jwt","user":"alice@example.com","expires_at":"2099-01-01T00:00:00Z"}`
	}

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"upstream=1"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
		Request:    req,
	}, nil
}

// fakeAnswer has fields no upstream documents, a number no float64 holds and
// spacing no encoder would write, so any decoding on the way through shows.
const fakeAnswer = `{ "status":"OK", "networks":[], "undocumented":{"n":18446744073709551615,"none":null},  "result":"0x10" }` + "\n"

func (u *fakeUpstream) take() []string {
	u.mu.Lock()
	defer u.mu.Unlock()

	calls := u.calls
	u.calls = nil

	return calls
}

var fakeRoutes = []proxy.ClientRoute{{
	Name: "hosted",
	Client: &routingProxyClient{
		url:          "https://hosted.proxy",
		token:        "server-token",
		clickhouse:   []types.DatasourceInfo{{Type: "clickhouse", Name: "xatu"}},
		prometheus:   []types.DatasourceInfo{{Type: "prometheus", Name: "metrics"}},
		benchmarkoor: []types.DatasourceInfo{{Type: "benchmarkoor", Name: "bench", Metadata: map[string]string{"ui_url": "https://bench.example"}}},
		devnet: []types.DatasourceInfo{
			{Type: "devnet", Name: "spamoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
			{Type: "devnet", Name: "assertoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
			{Type: "devnet", Name: "upgradoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
			{Type: "devnet", Name: "token", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
		},
		ethnode: true,
	},
}}

type fakeCartographoor struct {
	cartographoor.CartographoorClient
	networks map[string]discovery.Network
}

func (f fakeCartographoor) GetAllNetworks() map[string]discovery.Network         { return f.networks }
func (f fakeCartographoor) GetActiveNetworks() map[string]discovery.Network      { return f.networks }
func (f fakeCartographoor) GetActiveGroups() map[string][]string                 { return nil }
func (f fakeCartographoor) GetGroups() []string                                  { return nil }
func (f fakeCartographoor) GetGroup(string) (map[string]discovery.Network, bool) { return nil, false }
func (f fakeCartographoor) GetNetwork(name string) (discovery.Network, bool) {
	network, ok := f.networks[name]

	return network, ok
}

func fakeService(t *testing.T, upstream http.RoundTripper, delegated bool) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc := testRoutingService(t, upstream, fakeRoutes)
	if delegated {
		svc = hostedTestService(t, upstream, fakeRoutes)
	}

	svc.moduleRegistry = module.NewRegistry(log)
	svc.moduleRegistry.Add(blockarchive.New())

	if err := svc.moduleRegistry.InitModule("block_archive", nil); err != nil {
		t.Fatal(err)
	}

	svc.resourceRegistry = resource.NewRegistry(log)
	svc.uploads = newUploadStore()
	testTrustedListener(svc).BaseURL = "https://panda.test"
	svc.cartographoorClient = fakeCartographoor{networks: map[string]discovery.Network{
		"testnet": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Dora:    "https://dora.testnet.example",
			Forky:   "https://forky.testnet.example",
			Tracoor: "https://tracoor.testnet.example",
		}},
		"devnet-a": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Spamoor:   "https://spamoor.devnet-a.ethpandaops.io",
			Assertoor: "https://assertoor.devnet-a.ethpandaops.io",
			Upgradoor: "https://upgradoor.devnet-a.ethpandaops.io",
		}},
	}}

	return svc
}

var sampleValues = map[string]any{
	"datasource":      "xatu",
	"network":         "testnet",
	"instance":        "node-1",
	"service":         "spamoor",
	"workflow":        "deploy",
	"index_or_pubkey": "1",
	"slot_or_hash":    "1",
	"number_or_hash":  "1",
	"epoch":           "1",
	"address":         "0x" + strings.Repeat("ab", 20),
	"frame_id":        "0d2855c9-cf83-4b0a-9d83-041f25d39bd5",
	"block_root":      "0x" + strings.Repeat("ab", 32),
	"path":            "/api/v1/node",
	"method":          "eth_blockNumber",
	"step":            "30s",
}

func sampleArgs(def operations.Definition) json.RawMessage {
	args := map[string]any{}

	for _, arg := range def.Args {
		if !arg.Required {
			continue
		}

		value, known := sampleValues[arg.Name]

		switch {
		case len(arg.Enum) > 0:
			value = arg.Enum[0]
		case arg.Name == "datasource" && def.Needs.Name == "prometheus":
			value = "metrics"
		case arg.Name == "network" && (strings.HasPrefix(def.ID, "devnet.") || def.Needs.Kind == operations.RequiresFeature && def.Needs.Name != proxy.FeatureFaucet):
			value = "devnet-a"
		case known:
		case arg.Type == "integer":
			value = 1
		case arg.Type == "boolean":
			value = true
		case arg.Type == "array":
			value = []any{"node"}
		case arg.Type == "object":
			value = map[string]any{"k": "v"}
		default:
			value = "x"
		}

		args[arg.Name] = value
	}

	data, _ := json.Marshal(args)

	return data
}

type usageCapture struct {
	mu   sync.Mutex
	uses []string
}

func (u *usageCapture) record(_ context.Context, operation string, failed, denied bool) {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.uses = append(u.uses, fmt.Sprintf("%s failed=%v denied=%v", operation, failed, denied))
}

func (u *usageCapture) take() []string {
	u.mu.Lock()
	defer u.mu.Unlock()

	uses := u.uses
	u.uses = nil

	return uses
}

func connectionClient(t *testing.T, svc *service, perms grant.Permissions, usage *usageCapture) *client.Client {
	t.Helper()

	c, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, perms, usage.record))))

	return c
}

func servedBy(routes []route, auth listenerAuth) []route {
	return slices.DeleteFunc(routes, func(rt route) bool { return auth[rt.credential] == nil })
}

func (s *service) trustedRoutes() []route { return servedBy(s.routes(), s.trustedCredentials()) }

func (s *service) publicRoutes() []route {
	return servedBy(s.routes(), s.publicCredentials(testIdentity{agent: passThrough, person: passThrough}))
}
