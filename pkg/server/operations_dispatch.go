package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

func (s *service) operationBindings() []operations.Binding {
	return slices.Concat(
		s.datasourceBindings(),
		s.resourceBindings(),
		s.workflowBindings(),
		s.uploadBindings(),
		s.clickHouseBindings(),
		s.prometheusBindings(),
		s.doraBindings(),
		s.forkyBindings(),
		s.ethNodeBindings(),
		s.cbtBindings(),
		s.benchmarkoorBindings(),
		s.devnetBindings(),
		s.tracoorBindings(),
		s.specsBindings(),
		s.blockArchiveBindings(),
		s.networkBindings(),
		s.evmBindings(),
		s.clusterBindings(),
	)
}

func declaredOperations() []operations.Definition {
	return append(operations.Declared(), devnet.Definitions()...)
}

// operationCatalog holds the operations agents may be offered.
var operationCatalog = slices.DeleteFunc(declaredOperations(), func(d operations.Definition) bool { return !d.Agent })

func catalogOperation(id string) (operations.Definition, bool) {
	i := slices.IndexFunc(operationCatalog, func(d operations.Definition) bool { return d.ID == id })
	if i < 0 {
		return operations.Definition{}, false
	}

	return operationCatalog[i], true
}

func (s *service) operationRegistry() (*operations.Registry, error) {
	s.registryOnce.Do(func() {
		s.registry, s.registryErr = operations.NewRegistry(declaredOperations(), s.operationBindings())
	})

	return s.registry, s.registryErr
}

func (s *service) serveOperation(operationID string, w http.ResponseWriter, r *http.Request) bool {
	registry, err := s.operationRegistry()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())

		return true
	}

	def, ok := registry.Definition(operationID)
	if !ok {
		return false
	}

	if def.Effect == operations.Trigger && r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, operationID+" changes something and takes POST")

		return true
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid request body: "+err.Error())

		return true
	}

	args, err := callArgs(def, body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return true
	}

	media, err := s.execute(r.Context(), operationID, args)
	writeOperationResult(w, media, err)

	return true
}

func callArgs(def operations.Definition, call []byte) (json.RawMessage, error) {
	var request struct {
		Args json.RawMessage `json:"args"`
	}

	if err := json.Unmarshal(call, &request); err != nil {
		return nil, fmt.Errorf(`the call must be JSON {"args": {...}}: %w`, err)
	}

	var members map[string]json.RawMessage
	if err := json.Unmarshal(call, &members); err != nil {
		return nil, err
	}

	for _, arg := range def.Args {
		if _, outside := members[arg.Name]; outside {
			return nil, fmt.Errorf(`%s belongs inside args, like every argument of %s: {"args": {%q: ...}}`, arg.Name, def.ID, arg.Name)
		}
	}

	return request.Args, nil
}

func (s *service) execute(ctx context.Context, id string, args json.RawMessage) (operations.Media, error) {
	auth, ok := authorityFrom(ctx)
	if !ok {
		return operations.Media{}, operations.NewError(http.StatusUnauthorized, errNoAuthority.Error())
	}

	registry, err := s.operationRegistry()
	if err != nil {
		return operations.Media{}, err
	}

	def, ok := registry.Definition(id)
	if !ok {
		return operations.Media{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown operation %q", id))
	}

	if auth.kind != principalOperator {
		var sent map[string]any

		if len(args) > 0 && json.Unmarshal(args, &sent) != nil {
			return operations.Media{}, operations.NewError(http.StatusBadRequest, "args must be an object")
		}

		if status, reason := auth.refusal(def, sent); status != 0 {
			return operations.Media{}, operations.NewError(status, reason)
		}
	}

	return registry.Execute(ctx, id, args)
}

func writeOperationResult(w http.ResponseWriter, media operations.Media, err error) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")

	var failed *operations.Error

	switch {
	case errors.As(err, &failed):
		copyHeader(w.Header(), failed.Header)
		writeAPIError(w, failed.Status, failed.Message)
	case err != nil:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	default:
		status := media.Status
		if status == 0 {
			status = http.StatusOK
		}

		copyHeader(w.Header(), media.Header)

		if media.ContentType != "" {
			w.Header().Set("Content-Type", media.ContentType)
		}

		w.WriteHeader(status)

		if media.Body != nil {
			_, _ = io.Copy(w, media.Body)
		}
	}
}

func copyHeader(dst, src http.Header) {
	for name, values := range src {
		dst[name] = slices.Clone(values)
	}
}

// datasourceGet passes on what a datasource's API answers, unchanged.
func (s *service) datasourceGet(ctx context.Context, datasourceType, datasource, path string, params url.Values) (operations.Media, error) {
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	body, status, header, err := s.proxyDatasourceRequest(ctx, datasourceType, datasource, http.MethodGet, path, nil,
		http.Header{handlers.DatasourceHeader: []string{datasource}})
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	if status < 200 || status >= 300 {
		return operations.Media{}, upstreamError(status, body)
	}

	return operations.Media{ContentType: header.Get("Content-Type"), Body: bytes.NewReader(body)}, nil
}

// upstreamError reports an upstream's failure, by its error field when the
// body is JSON that has one.
func upstreamError(status int, body []byte) *operations.Error {
	var failure struct {
		Error string `json:"error"`
	}

	if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
		return operations.NewError(status, failure.Error)
	}

	return operations.NewError(status, strings.TrimSpace(string(body)))
}
