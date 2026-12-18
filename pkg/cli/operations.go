package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/ethpandaops/panda/pkg/operations"
)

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

	data, status, header, err := serverDo(ctx, http.MethodPost, "/api/v2/operations/"+op.ID, bytes.NewReader(body), nil,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return res, err
	}

	if status < 200 || status >= 300 {
		return res, decodeAPIError(status, data)
	}

	res.raw = data

	printNote(header.Get(operations.NoteHeader))

	if media, ok := any(&res.value).(*operations.Media); ok {
		*media = operations.Media{Status: status, ContentType: header.Get("Content-Type"), Header: header, Body: bytes.NewReader(data)}

		return res, nil
	}

	res.value, err = operations.DecodeResult[R](data)
	if err != nil {
		return res, fmt.Errorf("the server answered %s in a shape this panda does not read (%w); "+
			"panda and the server may be different versions, so upgrade the older one", op.ID, err)
	}

	cleanStrings(&res.value)

	return res, nil
}

func writeMedia(media operations.Media) error {
	_, err := io.Copy(os.Stdout, media.Body)

	return err
}
