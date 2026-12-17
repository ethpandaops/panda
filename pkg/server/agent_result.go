package server

import (
	"bytes"
	"cmp"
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
	res, status := agentContent(id, trigger, media, err)
	if note := media.Header.Get(operations.NoteHeader); note != "" && !res.IsError {
		res.Content = append(res.Content, mcp.NewTextContent(note))
	}

	return res, status
}

func agentContent(id string, trigger bool, media operations.Media, err error) (*mcp.CallToolResult, int) {
	if err != nil {
		return mcp.NewToolResultError(agentError(err)), resultStatus(media, err)
	}

	var data []byte
	if media.Body != nil {
		if data, err = io.ReadAll(media.Body); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("reading the result of %s: %v", id, err)), http.StatusBadGateway
		}
	}

	status := resultStatus(media, nil)
	if status >= http.StatusBadRequest {
		return mcp.NewToolResultError(agentError(operations.NewError(status, string(data)))), status
	}

	if !textual(media.ContentType, data) {
		reason := fmt.Sprintf("returned %d bytes of %s, which MCP cannot carry because it is not text", len(data), cmp.Or(media.ContentType, "an unknown type"))
		if trigger {
			return mcp.NewToolResultText(fmt.Sprintf("%s ran and %s.", id, reason)), status
		}

		return mcp.NewToolResultError(fmt.Sprintf("%s %s; run it with the panda CLI and write the bytes to a file: panda query %s '<args as JSON>' > <file>",
			id, reason, id)), http.StatusNotAcceptable
	}

	if len(data) <= agentResultLimit {
		return mcp.NewToolResultText(string(data)), status
	}

	p, ok := firstPage(media.ContentType, data, agentResultLimit)
	switch {
	case !ok && trigger:
		return mcp.NewToolResultText(fmt.Sprintf("%s ran. Its result is %d bytes, more than the %d an agent result holds, with no list or text to show part of.",
			id, len(data), agentResultLimit)), status
	case !ok:
		return mcp.NewToolResultError(fmt.Sprintf("the result of %s is %d bytes, more than the %d an agent result holds, with no list or text to show part of; narrow the request",
			id, len(data), agentResultLimit)), http.StatusRequestEntityTooLarge
	case p.shown == p.total:
		return mcp.NewToolResultText(p.text), status
	}

	note := fmt.Sprintf("Showing the first %d of %d %s%s: the whole result is %d bytes, over the %d-byte limit of an agent result. Narrow the request to read the rest.",
		p.shown, p.total, p.unit, p.of(), len(data), agentResultLimit)

	return &mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent(p.text), mcp.NewTextContent(note)}}, status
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

	if p := firstRecords([]byte(message), agentResultLimit, false); p.shown > 0 {
		return fmt.Sprintf("%s\n\n[the error is %d bytes; these are its first %d of %d lines]", p.text, len(message), p.shown, p.total)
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
		mediaType == "application/x-yaml", strings.HasSuffix(mediaType, "+xml"):
		return utf8.Valid(data)
	default:
		return false
	}
}

func jsonMedia(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

type page struct {
	text         string
	shown, total int
	unit         string
	path         string
}

func (p page) of() string {
	if p.path == "" {
		return ""
	}

	return " in " + p.path
}

const pagedObjectDepth = 8

func firstPage(contentType string, data []byte, limit int) (page, bool) {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if jsonMedia(mediaType) {
		var compact bytes.Buffer
		if err := json.Compact(&compact, data); err != nil {
			return page{}, false
		}

		return pageJSON(compact.Bytes(), limit, "", pagedObjectDepth)
	}

	p := firstRecords(data, limit, mediaType == "text/csv")

	return p, p.shown > 0
}

func pageJSON(compact []byte, limit int, path string, depth int) (page, bool) {
	if len(compact) <= limit {
		return page{text: string(compact), shown: 1, total: 1}, true
	}

	switch compact[0] {
	case '[':
		return pageArray(compact, limit, path)
	case '"':
		return pageString(compact, limit, path)
	case '{':
		if depth == 0 {
			return page{}, false
		}

		return pageObject(compact, limit, path, depth-1)
	default:
		return page{}, false
	}
}

func pageArray(raw []byte, limit int, path string) (page, bool) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return page{}, false
	}

	var shown []string

	size := len("[]")
	for _, item := range items {
		if size+len(item)+1 > limit {
			break
		}

		shown = append(shown, string(item))
		size += len(item) + 1
	}

	return page{text: "[" + strings.Join(shown, ",") + "]", shown: len(shown), total: len(items), unit: "items", path: path}, len(shown) > 0
}

func pageString(raw []byte, limit int, path string) (page, bool) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return page{}, false
	}

	size, end, count := len(`""`), 0, 0
	for line := range strings.Lines(text) {
		encoded, _ := json.Marshal(line)
		if size+len(encoded)-2 > limit {
			break
		}

		end += len(line)
		size += len(encoded) - 2
		count++
	}

	encoded, _ := json.Marshal(text[:end])
	total := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1

	return page{text: string(encoded), shown: count, total: total, unit: "lines", path: path}, count > 0
}

func pageObject(raw []byte, limit int, path string, depth int) (page, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return page{}, false
	}

	var keys []string

	var values []json.RawMessage

	largest := -1
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return page{}, false
		}

		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return page{}, false
		}

		if largest < 0 || len(value) > len(values[largest]) {
			largest = len(values)
		}

		name, _ := key.(string)
		keys = append(keys, name)
		values = append(values, value)
	}

	if largest < 0 {
		return page{}, false
	}

	member := keys[largest]
	if path != "" {
		member = path + "." + member
	}

	inner, ok := pageJSON(values[largest], limit-(len(raw)-len(values[largest])), member, depth)
	if !ok {
		return page{}, false
	}

	values[largest] = json.RawMessage(inner.text)

	var rebuilt strings.Builder

	rebuilt.WriteByte('{')

	for i, key := range keys {
		if i > 0 {
			rebuilt.WriteByte(',')
		}

		encoded, _ := json.Marshal(key)
		rebuilt.Write(encoded)
		rebuilt.WriteByte(':')
		rebuilt.Write(values[i])
	}

	rebuilt.WriteByte('}')
	inner.text = rebuilt.String()

	return inner, rebuilt.Len() <= limit
}

// RFC 4180 lets a quoted field hold line breaks, so a record runs until its
// quotes are balanced.
func firstRecords(data []byte, limit int, csv bool) page {
	text := strings.TrimSuffix(string(data), "\n")
	p := page{unit: "lines"}
	if csv {
		p.unit = "records"
	}

	end, quoted := 0, false
	for line := range strings.SplitAfterSeq(text, "\n") {
		end += len(line)
		if csv && strings.Count(line, `"`)%2 == 1 {
			quoted = !quoted
		}
		if quoted && end < len(text) {
			continue
		}

		p.total++
		if end <= limit {
			p.shown++
			p.text = text[:end]
		}
	}

	return p
}
