package hosted

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	adminDays        = 30
	eventPageDefault = 50
	eventPageMax     = 200
)

func (s *Service) adminAPI(r chi.Router) {
	r.Use(requireAdmin)
	r.Get("/usage", s.handleAdminUsage)
	r.Get("/users", s.handleAdminUsers)
	r.Get("/users/{principal}", s.handleAdminUser)
	r.Get("/agents/{product}", s.handleAdminAgent)
	r.Get("/events", s.handleAdminEvents)
}

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "admins only"})
			return
		}

		next.ServeHTTP(w, r)
	})
}

func pathParam(r *http.Request, name string) (string, bool) {
	v := chi.URLParam(r, name)
	if r.URL.RawPath == "" {
		return v, true
	}

	v, err := url.PathUnescape(v)

	return v, err == nil
}

func (s *Service) activeSince() time.Time {
	return time.Now().Add(-s.cfg.IdleExpiry)
}

func notFound(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": message})
}

func (s *Service) handleAdminUsage(w http.ResponseWriter, r *http.Request) {
	totals, err := s.store.usageTotals(r.Context(), s.activeSince())
	if err != nil {
		s.serverError(w, err)
		return
	}

	products, err := s.store.usageByProduct(r.Context(), s.activeSince(), "")
	if err != nil {
		s.serverError(w, err)
		return
	}

	daily, err := s.store.dailyUsage(r.Context(), adminDays, usageScope{})
	if err != nil {
		s.serverError(w, err)
		return
	}

	operations, err := s.store.operationUsage(r.Context(), usageScope{})
	if err != nil {
		s.serverError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": time.Now().UTC(),
		"totals":       totals,
		"products":     nonNilSlice(products),
		"daily":        nonNilSlice(daily),
		"operations":   nonNilSlice(operations),
	})
}

func (s *Service) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.adminUsers(r.Context(), s.activeSince(), "")
	if err != nil {
		s.serverError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"users": nonNilSlice(users)})
}

func (s *Service) handleAdminUser(w http.ResponseWriter, r *http.Request) {
	principal, ok := pathParam(r, "principal")
	if !ok {
		notFound(w, "no such user")
		return
	}

	users, err := s.store.adminUsers(r.Context(), s.activeSince(), principal)
	if err != nil {
		s.serverError(w, err)
		return
	}

	if len(users) == 0 {
		notFound(w, "no such user")
		return
	}

	s.writeAdminDetail(w, r, "user", users[0], usageScope{Principal: principal})
}

func (s *Service) handleAdminAgent(w http.ResponseWriter, r *http.Request) {
	product, ok := pathParam(r, "product")
	if !ok {
		notFound(w, "no agent with that name")
		return
	}

	products, err := s.store.usageByProduct(r.Context(), s.activeSince(), product)
	if err != nil {
		s.serverError(w, err)
		return
	}

	if len(products) == 0 {
		notFound(w, "no agent with that name")
		return
	}

	s.writeAdminDetail(w, r, "agent", products[0], usageScope{Product: product})
}

func (s *Service) writeAdminDetail(w http.ResponseWriter, r *http.Request, key string, subject any, scope usageScope) {
	connections, err := s.store.adminConnections(r.Context(), s.activeSince(), scope)
	if err != nil {
		s.serverError(w, err)
		return
	}

	daily, err := s.store.dailyUsage(r.Context(), adminDays, scope)
	if err != nil {
		s.serverError(w, err)
		return
	}

	operations, err := s.store.operationUsage(r.Context(), scope)
	if err != nil {
		s.serverError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": time.Now().UTC(),
		key:            subject,
		"connections":  nonNilSlice(connections),
		"daily":        nonNilSlice(daily),
		"operations":   nonNilSlice(operations),
	})
}

func (s *Service) handleAdminEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := eventFilter{
		usageScope: usageScope{Principal: q.Get("principal"), Product: q.Get("product"), GrantID: q.Get("connection")},
		Kind:       q.Get("kind"),
		Outcome:    q.Get("outcome"),
		Limit:      eventPageDefault,
	}

	if v := q.Get("before"); v != "" {
		before, err := strconv.ParseInt(v, 10, 64)
		if err != nil || before <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "message": "before must be an event id"})
			return
		}

		filter.Before = before
	}

	if v := q.Get("limit"); v != "" {
		limit, err := strconv.Atoi(v)
		if err != nil || limit < 1 || limit > eventPageMax {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "message": "limit must be between 1 and " + strconv.Itoa(eventPageMax)})
			return
		}

		filter.Limit = limit
	}

	events, err := s.store.events(r.Context(), filter)
	if err != nil {
		s.serverError(w, err)
		return
	}

	var next *int64
	if len(events) == filter.Limit {
		next = &events[len(events)-1].ID
	}

	writeJSON(w, http.StatusOK, map[string]any{"events": nonNilSlice(events), "next_before": next})
}

func nonNilSlice[T any](v []T) []T {
	if v == nil {
		return []T{}
	}

	return v
}

type usageScope struct {
	Principal string
	Product   string
	GrantID   string
}

type productUsage struct {
	Product       string     `json:"product"`
	Connections   int64      `json:"connections"`
	Users         int64      `json:"users"`
	ActiveUsers7d int64      `json:"active_users_7d"`
	Calls7d       int64      `json:"calls_7d"`
	Errors7d      int64      `json:"errors_7d"`
	Denied7d      int64      `json:"denied_7d"`
	LastSeenAt    *time.Time `json:"last_seen_at"`
}

type dailyUsage struct {
	Date    string `json:"date"`
	Product string `json:"product"`
	Calls   int64  `json:"calls"`
}

type operationUsage struct {
	Operation string    `json:"operation"`
	Calls     int64     `json:"calls_7d"`
	Errors    int64     `json:"errors_7d"`
	Denied    int64     `json:"denied_7d"`
	Users     int64     `json:"users_7d"`
	LastAt    time.Time `json:"last_at"`
}

type adminUser struct {
	Principal   string     `json:"principal"`
	Username    string     `json:"username"`
	Name        string     `json:"name"`
	CreatedAt   time.Time  `json:"created_at"`
	Connections int64      `json:"connections"`
	Products    []string   `json:"products"`
	Calls7d     int64      `json:"calls_7d"`
	Errors7d    int64      `json:"errors_7d"`
	Denied7d    int64      `json:"denied_7d"`
	LastSeenAt  *time.Time `json:"last_seen_at"`
}

type adminConnection struct {
	ID            string      `json:"id"`
	Principal     string      `json:"principal"`
	Username      string      `json:"username"`
	Name          string      `json:"name"`
	Agent         agentInfo   `json:"agent"`
	Permissions   Permissions `json:"permissions"`
	Active        bool        `json:"active"`
	CreatedAt     time.Time   `json:"created_at"`
	LastUsedAt    *time.Time  `json:"last_used_at"`
	RevokedAt     *time.Time  `json:"revoked_at"`
	RevokedReason string      `json:"revoked_reason"`
	Calls7d       int64       `json:"calls_7d"`
	Errors7d      int64       `json:"errors_7d"`
	Denied7d      int64       `json:"denied_7d"`
}

type auditEvent struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	Kind      string          `json:"kind"`
	Principal string          `json:"principal"`
	Username  string          `json:"username"`
	Name      string          `json:"name"`
	GrantID   string          `json:"connection_id"`
	Product   string          `json:"product"`
	AgentName string          `json:"agent_name"`
	Operation string          `json:"operation"`
	Outcome   string          `json:"outcome"`
	Detail    json.RawMessage `json:"detail"`
}

type eventFilter struct {
	usageScope
	Kind    string
	Outcome string
	Before  int64
	Limit   int
}

const activeGrant = `(g.revoked_at IS NULL AND g.epoch = u.epoch AND COALESCE(g.last_used_at, g.created_at) > $1)`

const weekUsage = `
	SELECT grant_id, SUM(calls) AS calls, SUM(errors) AS errors, SUM(denied) AS denied
	FROM hosted_usage WHERE day > current_date - 7 GROUP BY grant_id`

func (s *store) usageByProduct(ctx context.Context, activeSince time.Time, product string) ([]productUsage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT g.product,
			COUNT(*) FILTER (WHERE `+activeGrant+`),
			COUNT(DISTINCT g.principal) FILTER (WHERE `+activeGrant+`),
			COUNT(DISTINCT g.principal) FILTER (WHERE g.last_used_at > now() - interval '7 days'),
			COALESCE(SUM(us.calls), 0), COALESCE(SUM(us.errors), 0), COALESCE(SUM(us.denied), 0),
			MAX(g.last_used_at)
		FROM hosted_grants g
		JOIN hosted_users u ON u.principal = g.principal
		LEFT JOIN (`+weekUsage+`) us ON us.grant_id = g.id
		WHERE $2 = '' OR g.product = $2
		GROUP BY g.product ORDER BY 5 DESC, 1`, activeSince, product)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (productUsage, error) {
		var p productUsage
		err := row.Scan(&p.Product, &p.Connections, &p.Users, &p.ActiveUsers7d, &p.Calls7d, &p.Errors7d, &p.Denied7d, &p.LastSeenAt)

		return p, err
	})
}

func (s *store) dailyUsage(ctx context.Context, days int, scope usageScope) ([]dailyUsage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT to_char(u.day, 'YYYY-MM-DD'), g.product, SUM(u.calls)
		FROM hosted_usage u JOIN hosted_grants g ON g.id = u.grant_id
		WHERE u.day > current_date - $1::int AND ($2 = '' OR g.principal = $2) AND ($3 = '' OR g.product = $3)
		GROUP BY u.day, g.product ORDER BY u.day, g.product`, days, scope.Principal, scope.Product)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (dailyUsage, error) {
		var d dailyUsage
		err := row.Scan(&d.Date, &d.Product, &d.Calls)

		return d, err
	})
}

func (s *store) operationUsage(ctx context.Context, scope usageScope) ([]operationUsage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT operation, COUNT(*), COUNT(*) FILTER (WHERE outcome = 'error'), COUNT(*) FILTER (WHERE outcome = 'denied'),
			COUNT(DISTINCT principal), MAX(at)
		FROM hosted_events
		WHERE kind = '`+eventCall+`' AND at > now() - interval '7 days'
			AND ($1 = '' OR principal = $1) AND ($2 = '' OR product = $2)
		GROUP BY operation ORDER BY 2 DESC, 1`, scope.Principal, scope.Product)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (operationUsage, error) {
		var o operationUsage
		err := row.Scan(&o.Operation, &o.Calls, &o.Errors, &o.Denied, &o.Users, &o.LastAt)

		return o, err
	})
}

type usageTotals struct {
	Users         int64 `json:"users"`
	ActiveUsers7d int64 `json:"active_users_7d"`
	Connections   int64 `json:"connections"`
	Calls7d       int64 `json:"calls_7d"`
}

func (s *store) usageTotals(ctx context.Context, activeSince time.Time) (usageTotals, error) {
	var t usageTotals

	err := s.db.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(DISTINCT g.principal) FROM hosted_grants g JOIN hosted_users u ON u.principal = g.principal WHERE `+activeGrant+`),
			(SELECT COUNT(DISTINCT principal) FROM hosted_grants WHERE last_used_at > now() - interval '7 days'),
			(SELECT COUNT(*) FROM hosted_grants g JOIN hosted_users u ON u.principal = g.principal WHERE `+activeGrant+`),
			(SELECT COALESCE(SUM(calls), 0) FROM hosted_usage WHERE day > current_date - 7)`, activeSince).
		Scan(&t.Users, &t.ActiveUsers7d, &t.Connections, &t.Calls7d)

	return t, err
}

func (s *store) adminUsers(ctx context.Context, activeSince time.Time, principal string) ([]adminUser, error) {
	rows, err := s.db.Query(ctx, `
		SELECT u.principal, u.username, u.name, u.created_at,
			COUNT(g.id) FILTER (WHERE `+activeGrant+`),
			COALESCE(array_agg(DISTINCT g.product) FILTER (WHERE `+activeGrant+`), '{}'),
			COALESCE(SUM(us.calls), 0), COALESCE(SUM(us.errors), 0), COALESCE(SUM(us.denied), 0),
			MAX(g.last_used_at)
		FROM hosted_users u
		LEFT JOIN hosted_grants g ON g.principal = u.principal
		LEFT JOIN (`+weekUsage+`) us ON us.grant_id = g.id
		WHERE $2 = '' OR u.principal = $2
		GROUP BY u.principal
		ORDER BY 7 DESC, 10 DESC NULLS LAST, u.username`, activeSince, principal)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (adminUser, error) {
		var u adminUser
		err := row.Scan(&u.Principal, &u.Username, &u.Name, &u.CreatedAt,
			&u.Connections, &u.Products, &u.Calls7d, &u.Errors7d, &u.Denied7d, &u.LastSeenAt)

		return u, err
	})
}

func (s *store) adminConnections(ctx context.Context, activeSince time.Time, scope usageScope) ([]adminConnection, error) {
	rows, err := s.db.Query(ctx, `
		SELECT g.id, g.principal, u.username, u.name, g.agent_name, g.permissions, `+activeGrant+`,
			g.created_at, g.last_used_at, g.revoked_at, g.revoked_reason,
			COALESCE(us.calls, 0), COALESCE(us.errors, 0), COALESCE(us.denied, 0),
			c.id, c.kind, c.name, c.host
		FROM hosted_grants g
		JOIN hosted_users u ON u.principal = g.principal
		JOIN hosted_clients c ON c.id = g.client_id
		LEFT JOIN (`+weekUsage+`) us ON us.grant_id = g.id
		WHERE ($2 = '' OR g.principal = $2) AND ($3 = '' OR g.product = $3)
		ORDER BY 7 DESC, g.revoked_at IS NOT NULL, COALESCE(g.last_used_at, g.created_at) DESC`,
		activeSince, scope.Principal, scope.Product)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (adminConnection, error) {
		var (
			c         adminConnection
			client    clientRecord
			agentName string
		)

		err := row.Scan(&c.ID, &c.Principal, &c.Username, &c.Name, &agentName, &c.Permissions, &c.Active,
			&c.CreatedAt, &c.LastUsedAt, &c.RevokedAt, &c.RevokedReason, &c.Calls7d, &c.Errors7d, &c.Denied7d,
			&client.ID, &client.Kind, &client.Name, &client.Host)
		c.Permissions = c.Permissions.normalized()
		c.Agent = agentFromClient(client, agentName)

		return c, err
	})
}

func (s *store) events(ctx context.Context, f eventFilter) ([]auditEvent, error) {
	rows, err := s.db.Query(ctx, `
		SELECT e.id, e.at, e.kind, e.principal, COALESCE(u.username, ''), COALESCE(u.name, ''),
			e.grant_id, e.product, e.agent_name, e.operation, e.outcome, e.detail
		FROM hosted_events e
		LEFT JOIN hosted_users u ON u.principal = e.principal
		WHERE ($1 = '' OR e.principal = $1) AND ($2 = '' OR e.product = $2) AND ($3 = '' OR e.grant_id = $3)
			AND ($4 = '' OR e.kind = $4) AND ($5 = '' OR e.outcome = $5) AND ($6::bigint = 0 OR e.id < $6::bigint)
		ORDER BY e.id DESC LIMIT $7`,
		f.Principal, f.Product, f.GrantID, f.Kind, f.Outcome, f.Before, f.Limit)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (auditEvent, error) {
		var e auditEvent
		err := row.Scan(&e.ID, &e.At, &e.Kind, &e.Principal, &e.Username, &e.Name,
			&e.GrantID, &e.Product, &e.AgentName, &e.Operation, &e.Outcome, &e.Detail)

		return e, err
	})
}
