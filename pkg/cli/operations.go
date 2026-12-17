package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
)

var operationCommands = map[string][]*cobra.Command{}

var skippedOperations = map[string]string{}

func covers(cmd *cobra.Command, defs ...operations.Definition) {
	for _, def := range defs {
		operationCommands[def.ID] = append(operationCommands[def.ID], cmd)
	}
}

// Skip records that no command runs op, and why. Keep it rare: an operation
// without a command is one people can reach only through panda query.
func Skip[A, R any](op *operations.Operation[A, R], reason string) {
	skippedOperations[op.ID] = reason
}

func knownOperations() []operations.Definition {
	return slices.Concat(operations.Declared(), devnet.Definitions())
}

type result[R any] struct {
	value R
	raw   []byte
}

func call[A, R any](ctx context.Context, op *operations.Operation[A, R], args A) (result[R], error) {
	var res result[R]

	body, err := json.Marshal(struct {
		Args A `json:"args"`
	}{args})
	if err != nil {
		return res, fmt.Errorf("encoding %s arguments: %w", op.ID, err)
	}

	data, status, header, err := serverDo(ctx, http.MethodPost, "/api/v1/operations/"+op.ID, bytes.NewReader(body), nil,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return res, err
	}

	if status < 200 || status >= 300 {
		return res, decodeAPIError(status, data)
	}

	res.raw = data

	if note := header.Get(operations.NoteHeader); note != "" {
		fmt.Fprintln(os.Stderr, "note: "+note)
	}

	if media, ok := any(&res.value).(*operations.Media); ok {
		*media = operations.Media{Status: status, ContentType: header.Get("Content-Type"), Header: header, Body: bytes.NewReader(data)}

		return res, nil
	}

	res.value, err = operations.DecodeResult[R](data)
	if err != nil {
		return res, fmt.Errorf("the server answered %s in a shape this panda does not read (%w); "+
			"panda and the server may be different versions, so upgrade the older one", op.ID, err)
	}

	return res, nil
}

func present[R any](res result[R], render func(R) error) error {
	if _, media := any(res.value).(operations.Media); media || !isJSON() {
		return render(res.value)
	}

	return printJSONBytes(res.raw)
}

func adapt[A, R any](cmd *cobra.Command, op *operations.Operation[A, R], args func([]string) (A, error), render func(R) error) *cobra.Command {
	covers(cmd, op.Definition)

	cmd.RunE = func(cmd *cobra.Command, positional []string) error {
		a, err := args(positional)
		if err != nil {
			return err
		}

		res, err := call(commandContext(cmd), op, a)
		if err != nil {
			return err
		}

		return present(res, render)
	}

	return cmd
}

func writeMedia(media operations.Media) error {
	_, err := io.Copy(os.Stdout, media.Body)

	return err
}
