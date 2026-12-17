package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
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
	)
}

func declaredOperations() []operations.Definition {
	return slices.Concat(operations.Declared(), devnet.Definitions())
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

	media, err := s.execute(r.Context(), operationID, body)
	writeOperationResult(w, media, err)

	return true
}

func (s *service) execute(ctx context.Context, id string, body operations.Body) (operations.Media, error) {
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

	var request operations.Request
	if auth.kind != principalOperator {
		if err := decodeJSONNumbers(bytes.NewReader(body), &request); err != nil {
			return operations.Media{}, operations.NewError(http.StatusBadRequest, "invalid request body: "+err.Error())
		}
	}

	if status, reason := auth.refusal(def, request.Args); status != 0 {
		return operations.Media{}, operations.NewError(status, reason)
	}

	return registry.Execute(ctx, id, body)
}

func writeOperationResult(w http.ResponseWriter, media operations.Media, err error) {
	var failed *operations.Error

	switch {
	case errors.As(err, &failed):
		copyHeader(w.Header(), failed.Header)
		if failed.ContentType != "" {
			w.Header().Set("Content-Type", failed.ContentType)
		}

		w.WriteHeader(failed.Status)
		_, _ = w.Write(failed.Body)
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
