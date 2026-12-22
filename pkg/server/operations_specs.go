package server

import (
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) specsBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.SpecsGetConstant, s.handleSpecsGetConstant),
		bindHandler(operations.SpecsListConstants, s.handleSpecsListConstants),
		bindHandler(operations.SpecsGetSpec, s.handleSpecsGetSpec),
	}
}

func (s *service) handleSpecsGetConstant(w http.ResponseWriter, r *http.Request) {
	if s.specsRegistry == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "consensus specs not available")
		return
	}

	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	name, err := requiredStringArg(req.Args, "name")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	fork := optionalStringArg(req.Args, "fork")

	constant, found := s.specsRegistry.GetConstant(name, fork)
	if !found {
		writeAPIError(w, http.StatusNotFound, "constant not found: "+name)
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{
			"name":  constant.Name,
			"value": constant.Value,
			"fork":  constant.Fork,
		},
	})
}

func (s *service) handleSpecsListConstants(w http.ResponseWriter, r *http.Request) {
	if s.specsRegistry == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "consensus specs not available")
		return
	}

	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	fork := optionalStringArg(req.Args, "fork")
	prefix := strings.ToUpper(optionalStringArg(req.Args, "prefix"))

	allConstants := s.specsRegistry.AllConstants()
	results := make([]map[string]string, 0, len(allConstants))

	for _, c := range allConstants {
		if fork != "" && c.Fork != fork {
			continue
		}

		if prefix != "" && !strings.HasPrefix(strings.ToUpper(c.Name), prefix) {
			continue
		}

		results = append(results, map[string]string{
			"name":  c.Name,
			"value": c.Value,
			"fork":  c.Fork,
		})
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{
			"constants": results,
			"count":     len(results),
		},
	})
}

func (s *service) handleSpecsGetSpec(w http.ResponseWriter, r *http.Request) {
	if s.specsRegistry == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "consensus specs not available")
		return
	}

	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	fork, err := requiredStringArg(req.Args, "fork")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	topic, err := requiredStringArg(req.Args, "topic")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	spec, found := s.specsRegistry.GetSpec(fork, topic)
	if !found {
		writeAPIError(w, http.StatusNotFound, "spec not found: "+fork+"/"+topic)
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{
			"fork":    spec.Fork,
			"topic":   spec.Topic,
			"title":   spec.Title,
			"content": spec.Content,
			"url":     spec.URL,
		},
	})
}
