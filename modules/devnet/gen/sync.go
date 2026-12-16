package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
	"gopkg.in/yaml.v3"
)

func syncSpec(path string, src upstream) error {
	url := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", src.Repository, src.Ref, src.Path)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	doc, err := toOpenAPI3(data)
	if err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}

	if doc.Info != nil && doc.Info.Version == "" {
		doc.Info.Version = src.Ref
	}

	tree, err := doc.MarshalYAML()
	if err != nil {
		return err
	}

	out, err := yaml.Marshal(tree)
	if err != nil {
		return err
	}

	header := fmt.Sprintf("# Synced from %s@%s:%s by make sync-specs; DO NOT EDIT.\n", src.Repository, src.Ref, src.Path)

	return os.WriteFile(path, append([]byte(header), out...), 0o600)
}

func toOpenAPI3(data []byte) (*openapi3.T, error) {
	var tree map[string]any
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(tree)
	if err != nil {
		return nil, err
	}

	if _, ok := tree["swagger"]; !ok {
		return openapi3.NewLoader().LoadFromData(encoded)
	}

	var doc2 openapi2.T
	if err := json.Unmarshal(encoded, &doc2); err != nil {
		return nil, err
	}

	return openapi2conv.ToV3(&doc2)
}
