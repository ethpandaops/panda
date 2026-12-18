package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/ethpandaops/panda/internal/version"
	clickhousemodule "github.com/ethpandaops/panda/modules/clickhouse"
	"github.com/ethpandaops/panda/pkg/attribution"
	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	serverDialTimeout   = 5 * time.Second
	serverProbeInterval = 10 * time.Second
	serverProbeTimeout  = 5 * time.Second
)

var serverHTTP = &http.Client{
	Transport:     &version.Transport{Base: serverTransport()},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func serverTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: serverDialTimeout, KeepAlive: 30 * time.Second}).DialContext

	return transport
}

type serverUnreachableError struct {
	url    string
	reason string
}

func (e *serverUnreachableError) Error() string {
	return fmt.Sprintf("the panda server at %s is not reachable: %s\n\n  hint: %s", e.url, e.reason, serverRecoveryHint(e.url))
}

func serverRecoveryHint(serverURL string) string {
	parsed, err := url.Parse(serverURL)
	if err != nil || !isLoopbackHost(parsed.Hostname()) {
		return "check that the server URL in your panda config is right and that the server is up"
	}

	return "run 'panda server status' to see its container and 'panda server logs' for why it stopped. " +
		"If a 'panda upgrade' stopped partway, run 'panda upgrade' again to finish it; otherwise run 'panda server start'"
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

type rawServerResponse struct {
	Body        []byte
	ContentType string
}

func serverDo(
	ctx context.Context,
	method, path string,
	body io.Reader,
	query url.Values,
	headers map[string]string,
) ([]byte, int, http.Header, error) {
	return serverDoLimit(ctx, method, path, body, query, headers, 0)
}

type responseTooLargeError struct {
	url   string
	limit int64
}

func (e *responseTooLargeError) Error() string {
	return fmt.Sprintf("the panda server at %s answered with more than %d bytes, which panda does not read", e.url, e.limit)
}

func serverDoLimit(
	ctx context.Context,
	method, path string,
	body io.Reader,
	query url.Values,
	headers map[string]string,
	limit int64,
) ([]byte, int, http.Header, error) {
	target, err := loadServerTarget()
	if err != nil {
		return nil, 0, nil, err
	}

	baseURL := target.url

	reqURL := baseURL + path
	if len(query) > 0 {
		reqURL += "?" + query.Encode()
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	go watchServer(ctx, cancel, baseURL)

	req, err := http.NewRequestWithContext(ctx, method, reqURL, body)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("creating request: %w", err)
	}

	for key, value := range headers {
		req.Header.Set(key, value)
	}

	if v := strings.TrimSpace(os.Getenv(attribution.EnvVar)); v != "" {
		req.Header.Set(attribution.Header, v)
	}

	if err := target.authorize(req, path); err != nil {
		return nil, 0, nil, err
	}

	resp, err := serverHTTP.Do(req)
	if err != nil {
		if unreachable := asServerUnreachable(ctx, baseURL, err); unreachable != nil {
			return nil, 0, nil, unreachable
		}

		return nil, 0, nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var reader io.Reader = resp.Body
	if limit > 0 {
		reader = io.LimitReader(resp.Body, limit+1)
	}

	data, err := io.ReadAll(reader)
	if err == nil && limit > 0 && int64(len(data)) > limit {
		return nil, resp.StatusCode, resp.Header.Clone(), &responseTooLargeError{url: baseURL, limit: limit}
	}

	if err != nil {
		if unreachable := asServerUnreachable(ctx, baseURL, err); unreachable != nil {
			return nil, resp.StatusCode, resp.Header.Clone(), unreachable
		}

		return nil, resp.StatusCode, resp.Header.Clone(), fmt.Errorf("reading response: %w", err)
	}

	bearerChallenge := resp.StatusCode == http.StatusUnauthorized && strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer ")
	if target.hosted && bearerChallenge {
		return nil, resp.StatusCode, resp.Header.Clone(), &hostedSignInError{url: baseURL, err: decodeAPIError(resp.StatusCode, data)}
	}

	authNotFound := resp.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/api/v1/auth/")
	if !target.hosted && (bearerChallenge || authNotFound && servesProtectedResourceMetadata(ctx, baseURL)) {
		return nil, resp.StatusCode, resp.Header.Clone(), &hostedModeNeededError{url: baseURL, configPath: target.configPath}
	}

	return data, resp.StatusCode, resp.Header.Clone(), nil
}

func watchServer(ctx context.Context, cancel context.CancelCauseFunc, baseURL string) {
	ticker := time.NewTicker(serverProbeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if err := probeServerHealth(ctx, baseURL); err != nil && ctx.Err() == nil {
			cancel(&serverUnreachableError{
				url:    baseURL,
				reason: fmt.Sprintf("it stopped answering (no reply to /health within %s)", serverProbeTimeout),
			})

			return
		}
	}
}

func probeServerHealth(ctx context.Context, baseURL string) error {
	ctx, cancel := context.WithTimeout(ctx, serverProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
	if err != nil {
		return err
	}

	resp, err := serverHTTP.Do(req)
	if err != nil {
		return err
	}

	_ = resp.Body.Close()

	return nil
}

func asServerUnreachable(ctx context.Context, baseURL string, err error) error {
	var unreachable *serverUnreachableError
	if errors.As(context.Cause(ctx), &unreachable) {
		return unreachable
	}

	var opErr *net.OpError

	switch {
	case isConnectionRefused(err):
		return &serverUnreachableError{url: baseURL, reason: "nothing is listening there (connection refused)"}
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return &serverUnreachableError{url: baseURL, reason: opErr.Err.Error()}
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		return &serverUnreachableError{url: baseURL, reason: "it closed the connection without answering"}
	default:
		return nil
	}
}

func serverGetJSON(ctx context.Context, path string, query url.Values, target any) error {
	data, status, _, err := serverDo(ctx, http.MethodGet, path, nil, query, nil)
	if err != nil {
		return err
	}

	if status < 200 || status >= 300 {
		return decodeAPIError(status, data)
	}

	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}

	cleanStrings(target)

	return nil
}

func serverPostJSON(ctx context.Context, path string, payload any, target any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshaling request: %w", err)
	}

	data, status, _, err := serverDo(
		ctx,
		http.MethodPost,
		path,
		bytes.NewReader(body),
		nil,
		map[string]string{"Content-Type": "application/json"},
	)
	if err != nil {
		return err
	}

	if status < 200 || status >= 300 {
		return decodeAPIError(status, data)
	}

	if target == nil {
		return nil
	}

	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}

	return nil
}

func serverOperationRaw(ctx context.Context, operationID string, args map[string]any) (*rawServerResponse, error) {
	body, err := json.Marshal(operations.Request{Args: args})
	if err != nil {
		return nil, fmt.Errorf("marshaling request: %w", err)
	}

	data, status, responseHeaders, err := serverDo(
		ctx,
		http.MethodPost,
		"/api/v2/operations/"+operationID,
		bytes.NewReader(body),
		nil,
		map[string]string{"Content-Type": "application/json"},
	)
	if err != nil {
		return nil, err
	}

	if status < 200 || status >= 300 {
		return nil, decodeAPIError(status, data)
	}

	return &rawServerResponse{
		Body:        data,
		ContentType: responseHeaders.Get("Content-Type"),
	}, nil
}

type apiError struct {
	Status  int
	Message string
	Body    []byte
}

func (e *apiError) Error() string {
	if hint := serverErrorHint(e.Status, e.Message); hint != "" {
		return fmt.Sprintf("HTTP %d: %s\n\n  hint: %s", e.Status, e.Message, hint)
	}

	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
}

func decodeAPIError(status int, data []byte) error {
	var message string

	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err == nil {
		if msg, ok := payload["error"].(string); ok && msg != "" {
			message = msg
		}
	}

	if message == "" {
		message = strings.TrimSpace(string(data))
	}

	return &apiError{Status: status, Message: message, Body: data}
}

func serverErrorHint(status int, message string) string {
	switch clickhousemodule.ClassifyQueryError(message) {
	case clickhousemodule.QueryErrorPrimaryKeyFilterRequired:
		return "ClickHouse requires a query shape that can use the table's primary-key/order-key columns; inspect key clauses with 'panda schema <cluster> <database> <table>' and add selective WHERE filters on those keys. Partition filters help bound work but may not satisfy force_primary_key. Do not disable force_primary_key on an unbounded scan; only append 'SETTINGS force_primary_key=0' when the query is otherwise tightly bounded and you can explain why the key cannot be used"
	case clickhousemodule.QueryErrorUnknownIdentifier:
		return "the SQL references a column or expression that is not available in the selected table; inspect the table with 'panda schema <cluster> <database> <table>' and adjust the SELECT, WHERE, and GROUP BY clauses"
	case clickhousemodule.QueryErrorNotAggregate:
		return "ClickHouse requires every selected expression to be aggregated or included in GROUP BY; update the SELECT/GROUP BY clauses or inspect examples with 'panda search examples <topic>'"
	case clickhousemodule.QueryErrorSyntax:
		return "ClickHouse rejected the SQL syntax; confirm dataset syntax with 'panda datasets <name>' and table shape with 'panda schema <cluster> <database> <table>'. For FINAL with aliases, use 'FROM table AS alias FINAL' or wrap the FINAL read in a subquery"
	case clickhousemodule.QueryErrorDatasourceNotFound:
		return "the first ClickHouse argument must be a datasource/cluster name; list them with 'panda datasources --type clickhouse' or 'panda clickhouse list-datasources'"
	case clickhousemodule.QueryErrorDistributedJoinDenied:
		return "ClickHouse denied a distributed subquery or join; filter each side before joining, use GLOBAL/ANY JOIN when appropriate for distributed tables, or resolve the small side first and pass literal filter values into the next query"
	case clickhousemodule.QueryErrorUnknownTable:
		return "the SQL references a table or database that is not available in the selected ClickHouse datasource; list datasources with 'panda datasources --type clickhouse' and inspect tables with 'panda schema <cluster> [database]'"
	case clickhousemodule.QueryErrorUnknownFunction:
		return "the SQL uses a ClickHouse function unavailable in this deployment/version; replace it with a supported function or simplify the expression, then rerun the query"
	case clickhousemodule.QueryErrorBadFunctionArguments:
		return "a SQL function received an incompatible argument type or shape; inspect column types with 'panda schema <cluster> <database> <table>' and cast deliberately where needed"
	case clickhousemodule.QueryErrorIllegalAggregation:
		return "ClickHouse does not allow aggregate functions nested inside other aggregate functions; compute the inner aggregate in one step, then materialize or simplify before applying an outer aggregate"
	case clickhousemodule.QueryErrorAliasRequired:
		return "ClickHouse requires explicit aliases for subqueries used in JOIN/CROSS JOIN contexts; add 'AS <alias>' to each subquery or table expression"
	case clickhousemodule.QueryErrorUnknown:
	}

	normalized := strings.ToLower(message)
	if strings.Contains(normalized, "clickhouse://tables/") &&
		strings.Contains(normalized, "invalid identifier") {
		return "schema resource paths use concrete ClickHouse identifiers in /<cluster>/<database>/<table>; dataset names, placeholders, and SQL clauses are not identifiers. Read 'panda datasets <name>' for placement/syntax, then substitute concrete names"
	}

	if strings.Contains(normalized, "clickhouse://tables/") &&
		strings.Contains(normalized, "cluster ") &&
		strings.Contains(normalized, "not found") {
		return "schema expects a ClickHouse datasource/cluster name, not a dataset name; list clusters with 'panda datasources --type clickhouse'. If starting from an example, use its Target and read 'panda datasets <name>' for placement/syntax"
	}

	if strings.Contains(normalized, "unknown dataset") {
		return "datasets are knowledge-pack IDs, not datasource names; list valid datasets with 'panda datasets'. Use 'panda datasources' for datasource names and 'panda schema <cluster>' for ClickHouse table discovery"
	}

	if strings.Contains(normalized, "prometheus datasource") && strings.Contains(normalized, "not found") {
		return "the first Prometheus argument must be a live datasource name; list them with 'panda prometheus list-datasources' or 'panda datasources --type prometheus'"
	}

	switch status {
	case http.StatusNotFound:
		return "the requested module, operation, datasource, or resource is not available on this server; check 'panda datasources' and 'panda resources'"
	case http.StatusBadGateway:
		return "an upstream datasource or node returned a gateway error; the target may be temporarily unreachable — retry, or confirm it is still advertised with 'panda datasources'"
	case http.StatusServiceUnavailable:
		return "the server is running but a required service is not available — check server logs with 'docker compose logs server'"
	default:
		return ""
	}
}

func isConnectionRefused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}

	return strings.Contains(err.Error(), "connection refused")
}
