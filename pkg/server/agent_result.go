package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/ethpandaops/panda/pkg/operations"
)

func agentResult(id string, trigger bool, media operations.Media, err error) (*mcp.CallToolResult, int) {
	if err != nil {
		return mcp.NewToolResultError(agentError(err)), resultStatus(media, err)
	}

	var data []byte
	if media.Body != nil {
		if data, err = io.ReadAll(media.Body); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("reading the result of %s: %v", id, err)), http.StatusBadGateway
		}
	}

	if !textual(media.ContentType, data) {
		tool := "query"
		if trigger {
			tool = "trigger"
		}

		return mcp.NewToolResultError(fmt.Sprintf(
			"%s returned %d bytes of %s, which MCP cannot carry because it is not text; run it with the panda CLI and write the bytes to a file: panda %s %s '<args as JSON>' > <file>",
			id, len(data), orUnknown(media.ContentType), tool, id)), http.StatusNotAcceptable
	}

	if len(data) <= agentResultLimit {
		return mcp.NewToolResultText(string(data)), resultStatus(media, nil)
	}

	page, shown, total, unit := firstPage(media.ContentType, data, agentResultLimit)
	if shown == 0 {
		return mcp.NewToolResultError(fmt.Sprintf(
			"the result of %s is %d bytes, more than the %d an agent result holds, and cannot be cut into whole items or lines; narrow the query, such as with LIMIT, a filter or a shorter range",
			id, len(data), agentResultLimit)), http.StatusRequestEntityTooLarge
	}

	note := fmt.Sprintf("Showing the first %d of %d %s: the whole result is %d bytes, over the %d-byte limit of an agent result. Narrow the query to read the rest.",
		shown, total, unit, len(data), agentResultLimit)

	return &mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent(page), mcp.NewTextContent(note)}}, resultStatus(media, nil)
}

func agentError(err error) string {
	var failed *operations.Error
	if !errors.As(err, &failed) {
		return err.Error()
	}

	message := strings.TrimSpace(failed.Error())
	if len(message) <= agentResultLimit {
		return message
	}

	page, shown, total, _ := firstLines([]byte(message), agentResultLimit)
	if shown > 0 {
		return fmt.Sprintf("%s\n\n[the error is %d bytes; these are its first %d of %d lines]", page, len(message), shown, total)
	}

	cut := agentResultLimit
	for !utf8.RuneStart(message[cut]) {
		cut--
	}

	return fmt.Sprintf("%s\n\n[the error is %d bytes on one line; these are its first %d]", message[:cut], len(message), cut)
}

func textual(contentType string, data []byte) bool {
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}

	switch {
	case strings.HasPrefix(mediaType, "text/"), jsonMedia(mediaType),
		mediaType == "application/x-ndjson", mediaType == "application/xml", mediaType == "application/yaml",
		strings.HasSuffix(mediaType, "+xml"):
		return utf8.Valid(data)
	default:
		return false
	}
}

func jsonMedia(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func firstPage(contentType string, data []byte, limit int) (page string, shown, total int, unit string) {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if !jsonMedia(mediaType) {
		return firstLines(data, limit)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return "", 0, 0, "items"
	}

	var items []string

	size := len("[]")

	for decoder.More() {
		var item json.RawMessage
		if err := decoder.Decode(&item); err != nil {
			return "", 0, 0, "items"
		}

		if total++; len(items) == total-1 && size+len(item)+1 <= limit {
			items = append(items, string(item))
			size += len(item) + 1
		}
	}

	if len(items) == 0 {
		return "", 0, total, "items"
	}

	return "[" + strings.Join(items, ",") + "]", len(items), total, "items"
}

func firstLines(data []byte, limit int) (string, int, int, string) {
	lines := strings.SplitAfter(strings.TrimSuffix(string(data), "\n"), "\n")

	var page strings.Builder

	shown := 0
	for _, line := range lines {
		if page.Len()+len(line) > limit {
			break
		}

		page.WriteString(line)
		shown++
	}

	return page.String(), shown, len(lines), "lines"
}

func orUnknown(contentType string) string {
	if contentType == "" {
		return "an unknown type"
	}

	return contentType
}
