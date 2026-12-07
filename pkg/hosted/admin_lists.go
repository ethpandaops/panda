package hosted

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	listPageDefault = 25
	listPageMax     = 100
	listOffsetMax   = 100_000
	listSearchMax   = 100
)

type listQuery struct {
	search string
	order  string
	limit  int
	offset int
}

type listColumns struct {
	sorts       map[string]string
	defaultSort string
	tiebreak    string
}

var errInvalidList = errors.New("invalid list parameters")

func parseList(r *http.Request, cols listColumns) (listQuery, error) {
	q := r.URL.Query()
	l := listQuery{limit: listPageDefault}

	if search := strings.TrimSpace(q.Get("q")); search != "" {
		if len(search) > listSearchMax {
			return l, fmt.Errorf("%w: q is longer than %d bytes", errInvalidList, listSearchMax)
		}

		l.search = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
	}

	sort := q.Get("sort")
	if sort == "" {
		sort = cols.defaultSort
	}

	column, ok := cols.sorts[sort]
	if !ok {
		return l, fmt.Errorf("%w: unknown sort %q", errInvalidList, sort)
	}

	direction := "DESC"

	switch q.Get("order") {
	case "", "desc":
	case "asc":
		direction = "ASC"
	default:
		return l, fmt.Errorf("%w: order must be asc or desc", errInvalidList)
	}

	l.order = column + " " + direction + " NULLS LAST, " + cols.tiebreak

	var err error
	if l.limit, err = intParam(q.Get("limit"), listPageDefault, 1, listPageMax); err != nil {
		return l, fmt.Errorf("%w: limit %w", errInvalidList, err)
	}

	if l.offset, err = intParam(q.Get("offset"), 0, 0, listOffsetMax); err != nil {
		return l, fmt.Errorf("%w: offset %w", errInvalidList, err)
	}

	return l, nil
}

func intParam(raw string, fallback, minimum, maximum int) (int, error) {
	if raw == "" {
		return fallback, nil
	}

	v, err := strconv.Atoi(raw)
	if err != nil || v < minimum || v > maximum {
		return 0, fmt.Errorf("must be between %d and %d", minimum, maximum)
	}

	return v, nil
}

func (s *Service) writeList(w http.ResponseWriter, r *http.Request, key string, cols listColumns, load func(context.Context, listQuery) (any, int64, error)) {
	l, err := parseList(r, cols)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "message": err.Error()})
		return
	}

	rows, total, err := load(r.Context(), l)
	if err != nil {
		s.serverError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{key: rows, "total": total})
}

var userColumns = listColumns{
	sorts: map[string]string{
		"username": "username", "connections": "connections", "calls_7d": "calls_7d", "errors_7d": "errors_7d",
		"denied_7d": "denied_7d", "last_seen_at": "last_seen_at", "created_at": "created_at",
	},
	defaultSort: "calls_7d",
	tiebreak:    "username, principal",
}

var agentColumns = listColumns{
	sorts: map[string]string{
		"product": "product", "connections": "connections", "users": "users", "active_users_7d": "active_users_7d",
		"calls_7d": "calls_7d", "errors_7d": "errors_7d", "denied_7d": "denied_7d", "last_seen_at": "last_seen_at",
	},
	defaultSort: "calls_7d",
	tiebreak:    "product",
}

var connectionColumns = listColumns{
	sorts: map[string]string{
		"username": "username", "agent": "agent_name", "status": "status", "calls_7d": "calls_7d", "errors_7d": "errors_7d",
		"denied_7d": "denied_7d", "last_used_at": "last_activity", "created_at": "created_at",
	},
	defaultSort: "last_used_at",
	tiebreak:    "id",
}

const (
	statusActive  = "active"
	statusExpired = "expired"
	statusRevoked = "revoked"
)

func (s *Service) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	s.writeList(w, r, "users", userColumns, func(ctx context.Context, l listQuery) (any, int64, error) {
		return s.store.adminUsers(ctx, s.activeSince(), "", l)
	})
}

func (s *Service) handleAdminAgents(w http.ResponseWriter, r *http.Request) {
	s.writeList(w, r, "agents", agentColumns, func(ctx context.Context, l listQuery) (any, int64, error) {
		return s.store.agentUsage(ctx, s.activeSince(), "", l)
	})
}

func (s *Service) handleAdminConnections(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope := usageScope{Principal: q.Get("principal"), Product: q.Get("product")}

	status := q.Get("status")
	switch status {
	case "", statusActive, statusExpired, statusRevoked:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "message": "status must be active, expired or revoked"})
		return
	}

	s.writeList(w, r, "connections", connectionColumns, func(ctx context.Context, l listQuery) (any, int64, error) {
		return s.store.adminConnections(ctx, s.activeSince(), scope, status, l)
	})
}

func collectList[T any](rows pgx.Rows, scan func(row pgx.CollectableRow, v *T) []any) ([]T, int64, error) {
	var total int64

	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (T, error) {
		var v T
		err := row.Scan(append(scan(row, &v), &total)...)

		return v, err
	})

	return nonNilSlice(out), total, err
}

func (s *store) adminUsers(ctx context.Context, activeSince time.Time, principal string, l listQuery) ([]adminUser, int64, error) {
	rows, err := s.db.Query(ctx, `
		WITH people AS (
			SELECT u.principal, u.username, u.name, u.created_at,
				COUNT(g.id) FILTER (WHERE `+activeGrant+`) AS connections,
				COALESCE(array_agg(DISTINCT g.product) FILTER (WHERE `+activeGrant+`), '{}') AS products,
				COALESCE(SUM(us.calls), 0) AS calls_7d, COALESCE(SUM(us.errors), 0) AS errors_7d,
				COALESCE(SUM(us.denied), 0) AS denied_7d, MAX(g.last_used_at) AS last_seen_at
			FROM hosted_users u
			LEFT JOIN hosted_grants g ON g.principal = u.principal
			LEFT JOIN (`+weekUsage+`) us ON us.grant_id = g.id
			WHERE ($2 = '' OR u.principal = $2) AND ($3 = '' OR u.username ILIKE $3 OR u.name ILIKE $3)
			GROUP BY u.principal)
		SELECT principal, username, name, created_at, connections, products, calls_7d, errors_7d, denied_7d, last_seen_at,
			COUNT(*) OVER ()
		FROM people ORDER BY `+l.order+` LIMIT $4 OFFSET $5`,
		activeSince, principal, l.search, l.limit, l.offset)
	if err != nil {
		return nil, 0, err
	}

	return collectList(rows, func(_ pgx.CollectableRow, u *adminUser) []any {
		return []any{&u.Principal, &u.Username, &u.Name, &u.CreatedAt, &u.Connections, &u.Products,
			&u.Calls7d, &u.Errors7d, &u.Denied7d, &u.LastSeenAt}
	})
}

func (s *store) agentUsage(ctx context.Context, activeSince time.Time, product string, l listQuery) ([]productUsage, int64, error) {
	rows, err := s.db.Query(ctx, `
		WITH agents AS (
			SELECT g.product,
				COUNT(*) FILTER (WHERE `+activeGrant+`) AS connections,
				COUNT(DISTINCT g.principal) FILTER (WHERE `+activeGrant+`) AS users,
				COUNT(DISTINCT g.principal) FILTER (WHERE g.last_used_at > now() - interval '7 days') AS active_users_7d,
				COALESCE(SUM(us.calls), 0) AS calls_7d, COALESCE(SUM(us.errors), 0) AS errors_7d,
				COALESCE(SUM(us.denied), 0) AS denied_7d, MAX(g.last_used_at) AS last_seen_at
			FROM hosted_grants g
			JOIN hosted_users u ON u.principal = g.principal
			LEFT JOIN (`+weekUsage+`) us ON us.grant_id = g.id
			WHERE ($2 = '' OR g.product = $2) AND ($3 = '' OR g.product ILIKE $3)
			GROUP BY g.product)
		SELECT product, connections, users, active_users_7d, calls_7d, errors_7d, denied_7d, last_seen_at, COUNT(*) OVER ()
		FROM agents ORDER BY `+l.order+` LIMIT $4 OFFSET $5`,
		activeSince, product, l.search, l.limit, l.offset)
	if err != nil {
		return nil, 0, err
	}

	return collectList(rows, func(_ pgx.CollectableRow, p *productUsage) []any {
		return []any{&p.Product, &p.Connections, &p.Users, &p.ActiveUsers7d, &p.Calls7d, &p.Errors7d, &p.Denied7d, &p.LastSeenAt}
	})
}

func (s *store) adminConnections(ctx context.Context, activeSince time.Time, scope usageScope, status string, l listQuery) ([]adminConnection, int64, error) {
	rows, err := s.db.Query(ctx, `
		WITH conns AS (
			SELECT g.id, g.principal, u.username, u.name, g.agent_name, g.permissions,
				CASE WHEN g.revoked_at IS NOT NULL THEN '`+statusRevoked+`'
					WHEN `+activeGrant+` THEN '`+statusActive+`' ELSE '`+statusExpired+`' END AS status,
				g.created_at, g.last_used_at, COALESCE(g.last_used_at, g.created_at) AS last_activity,
				g.revoked_at, g.revoked_reason,
				COALESCE(us.calls, 0) AS calls_7d, COALESCE(us.errors, 0) AS errors_7d, COALESCE(us.denied, 0) AS denied_7d,
				c.id AS client_id, c.kind, c.name AS client_name, c.host
			FROM hosted_grants g
			JOIN hosted_users u ON u.principal = g.principal
			JOIN hosted_clients c ON c.id = g.client_id
			LEFT JOIN (`+weekUsage+`) us ON us.grant_id = g.id
			WHERE ($2 = '' OR g.principal = $2) AND ($3 = '' OR g.product = $3)
				AND ($5 = '' OR g.agent_name ILIKE $5 OR u.username ILIKE $5 OR u.name ILIKE $5 OR c.id ILIKE $5))
		SELECT id, principal, username, name, agent_name, permissions, status, created_at, last_used_at, revoked_at,
			revoked_reason, calls_7d, errors_7d, denied_7d, client_id, kind, client_name, host, COUNT(*) OVER ()
		FROM conns WHERE $4 = '' OR status = $4
		ORDER BY `+l.order+` LIMIT $6 OFFSET $7`,
		activeSince, scope.Principal, scope.Product, status, l.search, l.limit, l.offset)
	if err != nil {
		return nil, 0, err
	}

	conns, total, err := collectList(rows, func(_ pgx.CollectableRow, c *adminConnection) []any {
		return []any{&c.ID, &c.Principal, &c.Username, &c.Name, &c.agentName, &c.Permissions, &c.Status,
			&c.CreatedAt, &c.LastUsedAt, &c.RevokedAt, &c.RevokedReason, &c.Calls7d, &c.Errors7d, &c.Denied7d,
			&c.client.ID, &c.client.Kind, &c.client.Name, &c.client.Host}
	})

	for i := range conns {
		conns[i].Permissions = conns[i].Permissions.normalized()
		conns[i].Agent = agentFromClient(conns[i].client, conns[i].agentName)
	}

	return conns, total, err
}
