package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errNotFound = errors.New("not found")

const schemaVersion = 1

const schemaV1 = `
CREATE TABLE hosted_users (
	principal TEXT PRIMARY KEY,
	subject TEXT NOT NULL,
	username TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	avatar_url TEXT NOT NULL DEFAULT '',
	groups TEXT[] NOT NULL DEFAULT '{}',
	upstream_refresh_token BYTEA,
	upstream_revoked_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE hosted_sessions (
	id_hash BYTEA PRIMARY KEY,
	principal TEXT NOT NULL REFERENCES hosted_users(principal) ON DELETE CASCADE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE hosted_clients (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	host TEXT NOT NULL DEFAULT '',
	redirect_uris TEXT[] NOT NULL DEFAULT '{}',
	auth_method TEXT NOT NULL,
	secret_hash BYTEA,
	jwks_uri TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	fetched_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE hosted_grants (
	id TEXT PRIMARY KEY,
	principal TEXT NOT NULL REFERENCES hosted_users(principal) ON DELETE CASCADE,
	client_id TEXT NOT NULL REFERENCES hosted_clients(id),
	agent_name TEXT NOT NULL,
	product TEXT NOT NULL,
	scopes TEXT[] NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	last_used_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	revoked_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX hosted_grants_principal ON hosted_grants (principal);

CREATE TABLE hosted_auth_requests (
	id TEXT PRIMARY KEY,
	data JSONB NOT NULL,
	code TEXT UNIQUE,
	expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE hosted_access_tokens (
	id TEXT PRIMARY KEY,
	grant_id TEXT NOT NULL REFERENCES hosted_grants(id) ON DELETE CASCADE,
	expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE hosted_refresh_tokens (
	token_hash BYTEA PRIMARY KEY,
	grant_id TEXT NOT NULL REFERENCES hosted_grants(id) ON DELETE CASCADE,
	family TEXT NOT NULL,
	amr TEXT[] NOT NULL DEFAULT '{}',
	auth_time TIMESTAMPTZ NOT NULL,
	used_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX hosted_refresh_tokens_family ON hosted_refresh_tokens (family);

CREATE TABLE hosted_device_codes (
	device_code TEXT PRIMARY KEY,
	user_code TEXT NOT NULL UNIQUE,
	client_id TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
	scopes TEXT[] NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL,
	principal TEXT,
	grant_id TEXT,
	denied BOOLEAN NOT NULL DEFAULT false,
	decided_at TIMESTAMPTZ
);

CREATE TABLE hosted_usage (
	grant_id TEXT NOT NULL REFERENCES hosted_grants(id) ON DELETE CASCADE,
	day DATE NOT NULL,
	calls BIGINT NOT NULL DEFAULT 0,
	errors BIGINT NOT NULL DEFAULT 0,
	denied BIGINT NOT NULL DEFAULT 0,
	PRIMARY KEY (grant_id, day)
);
`

type store struct {
	db *pgxpool.Pool
}

func openStore(ctx context.Context, databaseURL string) (*store, error) {
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connecting to database: %w", err)
	}

	s := &store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()

		return nil, err
	}

	return s, nil
}

func (s *store) close() {
	s.db.Close()
}

func (s *store) migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(73810051)`); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS hosted_schema (version INT NOT NULL)`); err != nil {
			return err
		}

		var version int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM hosted_schema`).Scan(&version); err != nil {
			return err
		}

		if version >= schemaVersion {
			return nil
		}

		if _, err := tx.Exec(ctx, schemaV1); err != nil {
			return fmt.Errorf("applying schema: %w", err)
		}

		_, err := tx.Exec(ctx, `INSERT INTO hosted_schema (version) VALUES ($1)`, schemaVersion)

		return err
	})
}

type user struct {
	Principal       string
	Subject         string
	Username        string
	Name            string
	AvatarURL       string
	Groups          []string
	UpstreamRefresh []byte
	UpstreamRevoked bool
}

func (s *store) upsertUser(ctx context.Context, u user) error {
	u.Groups = nonNil(u.Groups)

	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_users (principal, subject, username, name, avatar_url, groups, upstream_refresh_token)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (principal) DO UPDATE SET
			subject = EXCLUDED.subject, username = EXCLUDED.username, name = EXCLUDED.name,
			avatar_url = EXCLUDED.avatar_url, groups = EXCLUDED.groups,
			upstream_refresh_token = EXCLUDED.upstream_refresh_token, upstream_revoked_at = NULL,
			updated_at = now()`,
		u.Principal, u.Subject, u.Username, u.Name, u.AvatarURL, u.Groups, u.UpstreamRefresh)

	return err
}

func (s *store) getUser(ctx context.Context, principal string) (user, error) {
	var u user

	var revokedAt *time.Time

	err := s.db.QueryRow(ctx, `
		SELECT principal, subject, username, name, avatar_url, groups, upstream_refresh_token, upstream_revoked_at
		FROM hosted_users WHERE principal = $1`, principal).
		Scan(&u.Principal, &u.Subject, &u.Username, &u.Name, &u.AvatarURL, &u.Groups, &u.UpstreamRefresh, &revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, errNotFound
	}

	u.UpstreamRevoked = revokedAt != nil

	return u, err
}

func (s *store) setUpstreamRefresh(ctx context.Context, principal string, encrypted []byte) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_users SET upstream_refresh_token = $2, updated_at = now() WHERE principal = $1`, principal, encrypted)

	return err
}

func (s *store) markUpstreamRevoked(ctx context.Context, principal string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE hosted_users SET upstream_refresh_token = NULL, upstream_revoked_at = now(), updated_at = now()
		WHERE principal = $1`, principal)

	return err
}

func (s *store) createSession(ctx context.Context, idHash []byte, principal string, expires time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO hosted_sessions (id_hash, principal, expires_at) VALUES ($1, $2, $3)`, idHash, principal, expires)

	return err
}

func (s *store) sessionPrincipal(ctx context.Context, idHash []byte) (string, error) {
	var principal string

	err := s.db.QueryRow(ctx, `SELECT principal FROM hosted_sessions WHERE id_hash = $1 AND expires_at > now()`, idHash).Scan(&principal)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errNotFound
	}

	return principal, err
}

func (s *store) deleteSession(ctx context.Context, idHash []byte) error {
	_, err := s.db.Exec(ctx, `DELETE FROM hosted_sessions WHERE id_hash = $1`, idHash)

	return err
}

type clientRecord struct {
	ID           string
	Kind         string
	Name         string
	Host         string
	RedirectURIs []string
	AuthMethod   string
	SecretHash   []byte
	JWKSURI      string
	FetchedAt    time.Time
}

const clientColumns = `id, kind, name, host, redirect_uris, auth_method, secret_hash, jwks_uri, fetched_at`

func scanClient(row pgx.Row) (clientRecord, error) {
	var c clientRecord

	err := row.Scan(&c.ID, &c.Kind, &c.Name, &c.Host, &c.RedirectURIs, &c.AuthMethod, &c.SecretHash, &c.JWKSURI, &c.FetchedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errNotFound
	}

	return c, err
}

func (s *store) getClient(ctx context.Context, id string) (clientRecord, error) {
	return scanClient(s.db.QueryRow(ctx, `SELECT `+clientColumns+` FROM hosted_clients WHERE id = $1`, id))
}

func (s *store) putClient(ctx context.Context, c clientRecord) error {
	c.RedirectURIs = nonNil(c.RedirectURIs)

	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_clients (id, kind, name, host, redirect_uris, auth_method, secret_hash, jwks_uri, fetched_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		ON CONFLICT (id) DO UPDATE SET
			kind = EXCLUDED.kind, name = EXCLUDED.name, host = EXCLUDED.host, redirect_uris = EXCLUDED.redirect_uris,
			auth_method = EXCLUDED.auth_method, secret_hash = EXCLUDED.secret_hash, jwks_uri = EXCLUDED.jwks_uri,
			fetched_at = now()`,
		c.ID, c.Kind, c.Name, c.Host, c.RedirectURIs, c.AuthMethod, c.SecretHash, c.JWKSURI)

	return err
}

type grantRecord struct {
	ID            string
	Principal     string
	ClientID      string
	AgentName     string
	Product       string
	Scopes        []string
	CreatedAt     time.Time
	LastUsedAt    *time.Time
	RevokedAt     *time.Time
	RevokedReason string
	Client        clientRecord
	Calls7d       int64
}

func (g grantRecord) active(now time.Time, idleExpiry time.Duration) bool {
	if g.RevokedAt != nil {
		return false
	}

	return now.Sub(g.lastActivity()) < idleExpiry
}

func (g grantRecord) lastActivity() time.Time {
	if g.LastUsedAt != nil {
		return *g.LastUsedAt
	}

	return g.CreatedAt
}

const grantSelect = `
	SELECT g.id, g.principal, g.client_id, g.agent_name, g.product, g.scopes, g.created_at, g.last_used_at,
		g.revoked_at, g.revoked_reason,
		c.id, c.kind, c.name, c.host, c.redirect_uris, c.auth_method, c.secret_hash, c.jwks_uri, c.fetched_at,
		COALESCE((SELECT SUM(u.calls) FROM hosted_usage u WHERE u.grant_id = g.id AND u.day > current_date - 7), 0)
	FROM hosted_grants g JOIN hosted_clients c ON c.id = g.client_id`

func scanGrant(row pgx.Row) (grantRecord, error) {
	var g grantRecord

	c := &g.Client

	err := row.Scan(&g.ID, &g.Principal, &g.ClientID, &g.AgentName, &g.Product, &g.Scopes, &g.CreatedAt, &g.LastUsedAt,
		&g.RevokedAt, &g.RevokedReason,
		&c.ID, &c.Kind, &c.Name, &c.Host, &c.RedirectURIs, &c.AuthMethod, &c.SecretHash, &c.JWKSURI, &c.FetchedAt,
		&g.Calls7d)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, errNotFound
	}

	return g, err
}

func (s *store) createGrant(ctx context.Context, g grantRecord) error {
	g.Scopes = nonNil(g.Scopes)

	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_grants (id, principal, client_id, agent_name, product, scopes) VALUES ($1, $2, $3, $4, $5, $6)`,
		g.ID, g.Principal, g.ClientID, g.AgentName, g.Product, g.Scopes)

	return err
}

func (s *store) getGrant(ctx context.Context, id string) (grantRecord, error) {
	return scanGrant(s.db.QueryRow(ctx, grantSelect+` WHERE g.id = $1`, id))
}

func (s *store) listGrants(ctx context.Context, principal string) ([]grantRecord, error) {
	rows, err := s.db.Query(ctx, grantSelect+` WHERE g.principal = $1 AND g.revoked_at IS NULL ORDER BY g.created_at DESC`, principal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var grants []grantRecord

	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}

		grants = append(grants, g)
	}

	return grants, rows.Err()
}

func (s *store) updateGrantScopes(ctx context.Context, principal, id string, scopes []string) error {
	scopes = nonNil(scopes)

	tag, err := s.db.Exec(ctx, `UPDATE hosted_grants SET scopes = $3 WHERE id = $2 AND principal = $1 AND revoked_at IS NULL`, principal, id, scopes)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) revokeGrant(ctx context.Context, principal, id, reason string) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $3
		WHERE id = $2 AND principal = $1 AND revoked_at IS NULL`, principal, id, reason)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) revokeAllGrants(ctx context.Context, principal, reason string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $2 WHERE principal = $1 AND revoked_at IS NULL`, principal, reason)

	return err
}

func (s *store) revokeGrantByID(ctx context.Context, id, reason string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $2 WHERE id = $1 AND revoked_at IS NULL`, id, reason)

	return err
}

func (s *store) recordUse(ctx context.Context, grantID string, failed, denied bool) error {
	_, err := s.db.Exec(ctx, `
		WITH touched AS (UPDATE hosted_grants SET last_used_at = now() WHERE id = $1)
		INSERT INTO hosted_usage (grant_id, day, calls, errors, denied) VALUES ($1, current_date, 1, $2, $3)
		ON CONFLICT (grant_id, day) DO UPDATE SET
			calls = hosted_usage.calls + 1, errors = hosted_usage.errors + $2, denied = hosted_usage.denied + $3`,
		grantID, boolInt(failed), boolInt(denied))

	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

func (s *store) putAuthRequest(ctx context.Context, req *authRequest) error {
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}

	_, err = s.db.Exec(ctx, `
		INSERT INTO hosted_auth_requests (id, data, expires_at) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET data = EXCLUDED.data`, req.ID, data, req.ExpiresAt)

	return err
}

func (s *store) getAuthRequest(ctx context.Context, id string) (*authRequest, error) {
	return s.scanAuthRequest(s.db.QueryRow(ctx, `SELECT data FROM hosted_auth_requests WHERE id = $1 AND expires_at > now()`, id))
}

func (s *store) authRequestByCode(ctx context.Context, code string) (*authRequest, error) {
	return s.scanAuthRequest(s.db.QueryRow(ctx, `SELECT data FROM hosted_auth_requests WHERE code = $1 AND expires_at > now()`, code))
}

func (s *store) scanAuthRequest(row pgx.Row) (*authRequest, error) {
	var data []byte

	if err := row.Scan(&data); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound
		}

		return nil, err
	}

	var req authRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}

	return &req, nil
}

func (s *store) saveAuthCode(ctx context.Context, id, code string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_auth_requests SET code = $2 WHERE id = $1`, id, code)

	return err
}

func (s *store) deleteAuthRequest(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM hosted_auth_requests WHERE id = $1`, id)

	return err
}

func (s *store) putAccessToken(ctx context.Context, id, grantID string, expires time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO hosted_access_tokens (id, grant_id, expires_at) VALUES ($1, $2, $3)`, id, grantID, expires)

	return err
}

func (s *store) accessTokenGrant(ctx context.Context, id string) (string, error) {
	var grantID string

	err := s.db.QueryRow(ctx, `SELECT grant_id FROM hosted_access_tokens WHERE id = $1 AND expires_at > now()`, id).Scan(&grantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errNotFound
	}

	return grantID, err
}

type refreshRecord struct {
	GrantID  string
	Family   string
	AMR      []string
	AuthTime time.Time
	Used     bool
}

func (s *store) putRefreshToken(ctx context.Context, hash []byte, r refreshRecord) error {
	r.AMR = nonNil(r.AMR)

	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_refresh_tokens (token_hash, grant_id, family, amr, auth_time) VALUES ($1, $2, $3, $4, $5)`,
		hash, r.GrantID, r.Family, r.AMR, r.AuthTime)

	return err
}

func (s *store) getRefreshToken(ctx context.Context, hash []byte) (refreshRecord, error) {
	var r refreshRecord

	var usedAt *time.Time

	err := s.db.QueryRow(ctx, `SELECT grant_id, family, amr, auth_time, used_at FROM hosted_refresh_tokens WHERE token_hash = $1`, hash).
		Scan(&r.GrantID, &r.Family, &r.AMR, &r.AuthTime, &usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound
	}

	r.Used = usedAt != nil

	return r, err
}

func (s *store) markRefreshUsed(ctx context.Context, hash []byte) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE hosted_refresh_tokens SET used_at = now() WHERE token_hash = $1 AND used_at IS NULL`, hash)
	if err != nil {
		return false, err
	}

	return tag.RowsAffected() == 0, nil
}

func (s *store) revokeRefreshFamily(ctx context.Context, family string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_refresh_tokens SET used_at = COALESCE(used_at, now()) WHERE family = $1`, family)

	return err
}

type deviceRecord struct {
	DeviceCode string
	UserCode   string
	ClientID   string
	AgentName  string
	Scopes     []string
	ExpiresAt  time.Time
	Principal  string
	GrantID    string
	Denied     bool
	Decided    bool
}

const deviceColumns = `device_code, user_code, client_id, agent_name, scopes, expires_at, COALESCE(principal, ''), COALESCE(grant_id, ''), denied, decided_at IS NOT NULL`

func scanDevice(row pgx.Row) (deviceRecord, error) {
	var d deviceRecord

	err := row.Scan(&d.DeviceCode, &d.UserCode, &d.ClientID, &d.AgentName, &d.Scopes, &d.ExpiresAt, &d.Principal, &d.GrantID, &d.Denied, &d.Decided)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errNotFound
	}

	return d, err
}

func (s *store) putDevice(ctx context.Context, d deviceRecord) error {
	d.Scopes = nonNil(d.Scopes)

	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_device_codes (device_code, user_code, client_id, agent_name, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, d.DeviceCode, d.UserCode, d.ClientID, d.AgentName, d.Scopes, d.ExpiresAt)

	return err
}

func (s *store) setDeviceAgentName(ctx context.Context, deviceCode, name string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_device_codes SET agent_name = $2 WHERE device_code = $1`, deviceCode, name)

	return err
}

func (s *store) deviceByDeviceCode(ctx context.Context, deviceCode string) (deviceRecord, error) {
	return scanDevice(s.db.QueryRow(ctx, `SELECT `+deviceColumns+` FROM hosted_device_codes WHERE device_code = $1`, deviceCode))
}

func (s *store) deviceByUserCode(ctx context.Context, userCode string) (deviceRecord, error) {
	return scanDevice(s.db.QueryRow(ctx, `SELECT `+deviceColumns+` FROM hosted_device_codes WHERE user_code = $1`, userCode))
}

func (s *store) consumeDevice(ctx context.Context, deviceCode string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM hosted_device_codes WHERE device_code = $1`, deviceCode)

	return err
}

func (s *store) decideDevice(ctx context.Context, userCode, principal, grantID string, denied bool) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE hosted_device_codes SET principal = $2, grant_id = NULLIF($3, ''), denied = $4, decided_at = now()
		WHERE user_code = $1 AND decided_at IS NULL AND expires_at > now()`, userCode, principal, grantID, denied)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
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

func (s *store) usageByProduct(ctx context.Context) ([]productUsage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT g.product,
			COUNT(*) FILTER (WHERE g.revoked_at IS NULL),
			COUNT(DISTINCT g.principal) FILTER (WHERE g.revoked_at IS NULL),
			COUNT(DISTINCT g.principal) FILTER (WHERE g.last_used_at > now() - interval '7 days'),
			COALESCE(SUM(u.calls), 0), COALESCE(SUM(u.errors), 0), COALESCE(SUM(u.denied), 0),
			MAX(g.last_used_at)
		FROM hosted_grants g
		LEFT JOIN (
			SELECT grant_id, SUM(calls) AS calls, SUM(errors) AS errors, SUM(denied) AS denied
			FROM hosted_usage WHERE day > current_date - 7 GROUP BY grant_id
		) u ON u.grant_id = g.id
		GROUP BY g.product ORDER BY 5 DESC, 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []productUsage

	for rows.Next() {
		var p productUsage
		if err := rows.Scan(&p.Product, &p.Connections, &p.Users, &p.ActiveUsers7d, &p.Calls7d, &p.Errors7d, &p.Denied7d, &p.LastSeenAt); err != nil {
			return nil, err
		}

		out = append(out, p)
	}

	return out, rows.Err()
}

func (s *store) dailyUsage(ctx context.Context, days int) ([]dailyUsage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT to_char(u.day, 'YYYY-MM-DD'), g.product, SUM(u.calls)
		FROM hosted_usage u JOIN hosted_grants g ON g.id = u.grant_id
		WHERE u.day > current_date - $1::int
		GROUP BY u.day, g.product ORDER BY u.day, g.product`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []dailyUsage

	for rows.Next() {
		var d dailyUsage
		if err := rows.Scan(&d.Date, &d.Product, &d.Calls); err != nil {
			return nil, err
		}

		out = append(out, d)
	}

	return out, rows.Err()
}

type usageTotals struct {
	Users         int64 `json:"users"`
	ActiveUsers7d int64 `json:"active_users_7d"`
	Connections   int64 `json:"connections"`
	Calls7d       int64 `json:"calls_7d"`
}

func (s *store) usageTotals(ctx context.Context) (usageTotals, error) {
	var t usageTotals

	err := s.db.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(DISTINCT principal) FROM hosted_grants WHERE revoked_at IS NULL),
			(SELECT COUNT(DISTINCT principal) FROM hosted_grants WHERE last_used_at > now() - interval '7 days'),
			(SELECT COUNT(*) FROM hosted_grants WHERE revoked_at IS NULL),
			(SELECT COALESCE(SUM(calls), 0) FROM hosted_usage WHERE day > current_date - 7)`).
		Scan(&t.Users, &t.ActiveUsers7d, &t.Connections, &t.Calls7d)

	return t, err
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}

	return values
}
