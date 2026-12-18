package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

func readResource(ctx context.Context, uri string) (*serverapi.ResourceResponse, error) {
	res, err := call(ctx, operations.ResourcesRead, operations.ResourcesReadArgs{URI: uri})

	var failed *apiError
	if errors.As(err, &failed) {
		return nil, formatResourceReadError(uri, failed.Status, failed.Body)
	}

	if err != nil {
		return nil, err
	}

	content, err := io.ReadAll(res.value.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", uri, err)
	}

	response := &serverapi.ResourceResponse{URI: uri, MIMEType: res.value.ContentType, Content: string(content)}
	cleanStrings(response)

	return response, nil
}
