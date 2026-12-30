package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ethpandaops/panda/pkg/grant"
)

var (
	errNotFound      = errors.New("not found")
	errGrantInactive = errors.New("the connection was revoked or expired")
	errRefreshReused = errors.New("refresh token was already used")
)

const schemaV1 = `
CREATE TABLE hosted_users (
	principal TEXT PRIMARY KEY,
	subject TEXT NOT NULL,
	username TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	avatar_url TEXT NOT NULL DEFAULT '',
	groups TEXT[] NOT NULL DEFAULT '{}',
	upstream_refresh_token BYTEA,
	epoch BIGINT NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE hosted_sessions (
	id_hash BYTEA PRIMARY KEY,
	principal TEXT NOT NULL REFERENCES hosted_users(principal) ON DELETE CASCADE,
	epoch BIGINT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX hosted_sessions_principal ON hosted_sessions (principal);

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
	epoch BIGINT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	last_used_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	revoked_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX hosted_grants_principal ON hosted_grants (principal);

CREATE TABLE hosted_auth_requests (
	id TEXT PRIMARY KEY,
	data JSONB NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied')),
	principal TEXT,
	grant_id TEXT,
	code_hash BYTEA UNIQUE,
	expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE hosted_access_tokens (
	id TEXT PRIMARY KEY,
	grant_id TEXT NOT NULL REFERENCES hosted_grants(id) ON DELETE CASCADE,
	scopes TEXT[] NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX hosted_access_tokens_grant ON hosted_access_tokens (grant_id);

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
CREATE INDEX hosted_refresh_tokens_grant ON hosted_refresh_tokens (grant_id);

CREATE TABLE hosted_device_codes (
	device_hash BYTEA PRIMARY KEY,
	user_code_hash BYTEA NOT NULL UNIQUE,
	wait_id TEXT NOT NULL UNIQUE,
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

const schemaV2 = `
ALTER TABLE hosted_users
	ADD COLUMN upstream_bearer BYTEA,
	ADD COLUMN upstream_bearer_expiry TIMESTAMPTZ,
	ADD COLUMN upstream_refreshed_at TIMESTAMPTZ;
`

const schemaV3 = `
ALTER TABLE hosted_grants
	ADD COLUMN permissions JSONB NOT NULL DEFAULT '{"all_data":false,"datasources":[],"workflows":[],"features":[]}';
UPDATE hosted_grants SET permissions = jsonb_set(permissions, '{all_data}', to_jsonb('panda:read' = ANY(scopes)));
ALTER TABLE hosted_grants DROP COLUMN scopes;
ALTER TABLE hosted_access_tokens DROP COLUMN scopes;
`

const schemaV4 = `
CREATE TABLE hosted_events (
	id BIGSERIAL PRIMARY KEY,
	at TIMESTAMPTZ NOT NULL DEFAULT now(),
	kind TEXT NOT NULL,
	principal TEXT NOT NULL,
	grant_id TEXT NOT NULL DEFAULT '',
	product TEXT NOT NULL DEFAULT '',
	agent_name TEXT NOT NULL DEFAULT '',
	operation TEXT NOT NULL DEFAULT '',
	outcome TEXT NOT NULL DEFAULT '',
	detail JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX hosted_events_at ON hosted_events (at);
CREATE INDEX hosted_events_principal ON hosted_events (principal, id);
CREATE INDEX hosted_events_grant ON hosted_events (grant_id, id);
CREATE INDEX hosted_events_product ON hosted_events USING hash (product);
`

const schemaV5 = `
UPDATE hosted_clients SET auth_method = 'none' WHERE kind = 'client_metadata';
`

const schemaV6 = `
CREATE TABLE hosted_cluster_sign_ins (
	grant_id TEXT PRIMARY KEY REFERENCES hosted_grants(id) ON DELETE CASCADE,
	sealed BYTEA NOT NULL,
	ended BOOLEAN NOT NULL DEFAULT false,
	approved_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
`

var schemaMigrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6}

const (
	eventConnected   = "connected"
	eventPermissions = "permissions_changed"
	eventRevoked     = "revoked"
	eventCall        = "call"
)

const logRevoked = `
	INSERT INTO hosted_events (kind, principal, grant_id, product, agent_name, detail)
	SELECT '` + eventRevoked + `', principal, id, product, agent_name, jsonb_build_object('reason', revoked_reason) FROM revoked`

type store struct {
	db *pgxpool.Pool
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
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

		for i := version; i < len(schemaMigrations); i++ {
			if _, err := tx.Exec(ctx, schemaMigrations[i]); err != nil {
				return fmt.Errorf("applying schema version %d: %w", i+1, err)
			}

			if _, err := tx.Exec(ctx, `INSERT INTO hosted_schema (version) VALUES ($1)`, i+1); err != nil {
				return err
			}
		}

		return nil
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
	UpstreamBearer  []byte
	BearerExpiry    time.Time
}

func (s *store) upsertUser(ctx context.Context, u user) error {
	u.Groups = nonNil(u.Groups)

	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_users (principal, subject, username, name, avatar_url, groups, upstream_refresh_token,
			upstream_bearer, upstream_bearer_expiry, upstream_refreshed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (principal) DO UPDATE SET
			subject = EXCLUDED.subject, username = EXCLUDED.username, name = EXCLUDED.name,
			avatar_url = EXCLUDED.avatar_url, groups = EXCLUDED.groups,
			upstream_refresh_token = EXCLUDED.upstream_refresh_token, upstream_bearer = EXCLUDED.upstream_bearer,
			upstream_bearer_expiry = EXCLUDED.upstream_bearer_expiry, upstream_refreshed_at = now(), updated_at = now()`,
		u.Principal, u.Subject, u.Username, u.Name, u.AvatarURL, u.Groups, u.UpstreamRefresh, u.UpstreamBearer, u.BearerExpiry)

	return err
}

func updateIdentity(ctx context.Context, db execer, id identity) error {
	_, err := db.Exec(ctx, `
		UPDATE hosted_users SET username = $2, name = $3, avatar_url = $4, groups = $5, updated_at = now()
		WHERE principal = $1`, id.Principal, id.Username, id.Name, id.AvatarURL, nonNil(id.Groups))

	return err
}

type upstreamState struct {
	Refresh      []byte
	Bearer       []byte
	BearerExpiry *time.Time
	RefreshedAt  *time.Time
}

func (s *store) withUpstreamLock(ctx context.Context, principal string, fn func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(73810052, hashtext($1))`, principal); err != nil {
			return err
		}

		return fn(tx)
	})
}

func loadUpstreamState(ctx context.Context, tx pgx.Tx, principal string) (upstreamState, error) {
	var st upstreamState

	err := tx.QueryRow(ctx, `
		SELECT upstream_refresh_token, upstream_bearer, upstream_bearer_expiry, upstream_refreshed_at
		FROM hosted_users WHERE principal = $1`, principal).
		Scan(&st.Refresh, &st.Bearer, &st.BearerExpiry, &st.RefreshedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, errNotFound
	}

	return st, err
}

func saveUpstreamRefresh(ctx context.Context, tx pgx.Tx, principal string, refresh []byte) error {
	_, err := tx.Exec(ctx, `
		UPDATE hosted_users SET upstream_refresh_token = $2, updated_at = now()
		WHERE principal = $1 AND upstream_refresh_token IS NOT NULL`, principal, refresh)

	return err
}

func saveUpstreamTokens(ctx context.Context, tx pgx.Tx, principal string, refresh, bearer []byte, expiry *time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE hosted_users SET upstream_refresh_token = $2, upstream_bearer = $3, upstream_bearer_expiry = $4,
			upstream_refreshed_at = now(), updated_at = now()
		WHERE principal = $1 AND upstream_refresh_token IS NOT NULL`, principal, refresh, bearer, expiry)

	return err
}

func (s *store) getUser(ctx context.Context, principal string) (user, error) {
	var u user

	err := s.db.QueryRow(ctx, `
		SELECT principal, subject, username, name, avatar_url, groups, upstream_refresh_token
		FROM hosted_users WHERE principal = $1`, principal).
		Scan(&u.Principal, &u.Subject, &u.Username, &u.Name, &u.AvatarURL, &u.Groups, &u.UpstreamRefresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, errNotFound
	}

	return u, err
}

func revokeUser(ctx context.Context, tx pgx.Tx, principal, reason string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE hosted_users SET epoch = epoch + 1, upstream_refresh_token = NULL, upstream_bearer = NULL,
			upstream_bearer_expiry = NULL, upstream_refreshed_at = NULL, updated_at = now()
		WHERE principal = $1`, principal); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM hosted_sessions WHERE principal = $1`, principal); err != nil {
		return err
	}

	_, err := tx.Exec(ctx, `
		WITH revoked AS (
			UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $2
			WHERE principal = $1 AND revoked_at IS NULL RETURNING *)`+logRevoked, principal, reason)

	return err
}

func (s *store) createSession(ctx context.Context, idHash []byte, principal string, expires time.Time) error {
	tag, err := s.db.Exec(ctx, `
		INSERT INTO hosted_sessions (id_hash, principal, epoch, expires_at)
		SELECT $1, principal, epoch, $3 FROM hosted_users WHERE principal = $2`, idHash, principal, expires)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) sessionPrincipal(ctx context.Context, idHash []byte) (string, error) {
	var principal string

	err := s.db.QueryRow(ctx, `
		SELECT s.principal FROM hosted_sessions s JOIN hosted_users u ON u.principal = s.principal
		WHERE s.id_hash = $1 AND s.expires_at > now() AND s.epoch = u.epoch`, idHash).Scan(&principal)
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
	FetchedAt    time.Time
}

const clientColumns = `id, kind, name, host, redirect_uris, auth_method, secret_hash, fetched_at`

func scanClient(row pgx.Row) (clientRecord, error) {
	var c clientRecord

	err := row.Scan(&c.ID, &c.Kind, &c.Name, &c.Host, &c.RedirectURIs, &c.AuthMethod, &c.SecretHash, &c.FetchedAt)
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
		INSERT INTO hosted_clients (id, kind, name, host, redirect_uris, auth_method, secret_hash, fetched_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now())
		ON CONFLICT (id) DO UPDATE SET
			kind = EXCLUDED.kind, name = EXCLUDED.name, host = EXCLUDED.host, redirect_uris = EXCLUDED.redirect_uris,
			auth_method = EXCLUDED.auth_method, secret_hash = EXCLUDED.secret_hash,
			fetched_at = now()`,
		c.ID, c.Kind, c.Name, c.Host, c.RedirectURIs, c.AuthMethod, c.SecretHash)

	return err
}

type grantRecord struct {
	ID            string
	Principal     string
	ClientID      string
	AgentName     string
	Product       string
	Permissions   Permissions
	CreatedAt     time.Time
	LastUsedAt    *time.Time
	RevokedAt     *time.Time
	RevokedReason string
	CurrentEpoch  bool
	Client        clientRecord
	Calls7d       int64
	Username      string
	Groups        []string
	ClustersSince *time.Time
}

func (g grantRecord) active(now time.Time, idleExpiry time.Duration) bool {
	if g.RevokedAt != nil || !g.CurrentEpoch {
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
	SELECT g.id, g.principal, g.client_id, g.agent_name, g.product, g.permissions, g.created_at, g.last_used_at,
		g.revoked_at, g.revoked_reason, g.epoch = u.epoch,
		c.id, c.kind, c.name, c.host, c.redirect_uris, c.auth_method, c.secret_hash, c.fetched_at,
		COALESCE((SELECT SUM(us.calls) FROM hosted_usage us WHERE us.grant_id = g.id AND us.day > current_date - 7), 0),
		u.username, u.groups,
		(SELECT cs.approved_at FROM hosted_cluster_sign_ins cs WHERE cs.grant_id = g.id AND NOT cs.ended)
	FROM hosted_grants g
	JOIN hosted_clients c ON c.id = g.client_id
	JOIN hosted_users u ON u.principal = g.principal`

func scanGrant(row pgx.Row) (grantRecord, error) {
	var g grantRecord

	c := &g.Client

	err := row.Scan(&g.ID, &g.Principal, &g.ClientID, &g.AgentName, &g.Product, &g.Permissions, &g.CreatedAt, &g.LastUsedAt,
		&g.RevokedAt, &g.RevokedReason, &g.CurrentEpoch,
		&c.ID, &c.Kind, &c.Name, &c.Host, &c.RedirectURIs, &c.AuthMethod, &c.SecretHash, &c.FetchedAt,
		&g.Calls7d, &g.Username, &g.Groups, &g.ClustersSince)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, errNotFound
	}

	g.Permissions = g.Permissions.Normalized()

	return g, err
}

func insertGrant(ctx context.Context, db execer, g grantRecord) error {
	tag, err := db.Exec(ctx, `
		WITH g AS (
			INSERT INTO hosted_grants (id, principal, client_id, agent_name, product, permissions, epoch)
			SELECT $1, principal, $3, $4, $5, $6, epoch FROM hosted_users WHERE principal = $2 RETURNING *)
		INSERT INTO hosted_events (kind, principal, grant_id, product, agent_name, detail)
		SELECT '`+eventConnected+`', principal, id, product, agent_name, jsonb_build_object('permissions', permissions) FROM g`,
		g.ID, g.Principal, g.ClientID, g.AgentName, g.Product, g.Permissions.Normalized())
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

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

func (s *store) updateGrantPermissions(ctx context.Context, principal, id string, perms Permissions) error {
	tag, err := s.db.Exec(ctx, `
		WITH g AS (
			UPDATE hosted_grants SET permissions = $3 WHERE id = $2 AND principal = $1 AND revoked_at IS NULL RETURNING *),
		ended AS (UPDATE hosted_cluster_sign_ins SET ended = true WHERE NOT $4 AND grant_id IN (SELECT id FROM g))
		INSERT INTO hosted_events (kind, principal, grant_id, product, agent_name, detail)
		SELECT '`+eventPermissions+`', principal, id, product, agent_name, jsonb_build_object('permissions', permissions) FROM g`,
		principal, id, perms.Normalized(), perms.Feature(grant.FeatureClusters))
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) revokeGrant(ctx context.Context, principal, id, reason string) error {
	tag, err := s.db.Exec(ctx, `
		WITH revoked AS (
			UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $3
			WHERE id = $2 AND principal = $1 AND revoked_at IS NULL RETURNING *)`+logRevoked, principal, id, reason)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) revokeAllGrants(ctx context.Context, principal, reason string) error {
	_, err := s.db.Exec(ctx, `
		WITH revoked AS (
			UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $2
			WHERE principal = $1 AND revoked_at IS NULL RETURNING *)`+logRevoked, principal, reason)

	return err
}

func (s *store) revokeGrantByID(ctx context.Context, id, reason string) error {
	_, err := s.db.Exec(ctx, `
		WITH revoked AS (
			UPDATE hosted_grants SET revoked_at = now(), revoked_reason = $2
			WHERE id = $1 AND revoked_at IS NULL RETURNING *)`+logRevoked, id, reason)

	return err
}

// withClusterSignIn runs fn with a connection's sealed cluster sign-in locked.
func (s *store) withClusterSignIn(ctx context.Context, grantID string, fn func(tx pgx.Tx, sealed []byte, ended bool) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var (
			sealed []byte
			ended  bool
		)

		err := tx.QueryRow(ctx, `SELECT sealed, ended FROM hosted_cluster_sign_ins WHERE grant_id = $1 FOR UPDATE`, grantID).Scan(&sealed, &ended)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}

		if err != nil {
			return err
		}

		return fn(tx, sealed, ended)
	})
}

func (s *store) hasClusterSignIn(ctx context.Context, grantID string) (bool, error) {
	var live bool

	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM hosted_cluster_sign_ins WHERE grant_id = $1 AND NOT ended)`, grantID).Scan(&live)

	return live, err
}

// endClusterSignIns makes a person's cluster sign-ins unusable until they are
// revoked at the issuer and deleted.
func endClusterSignIns(ctx context.Context, db execer, principal string) error {
	_, err := db.Exec(ctx, `
		UPDATE hosted_cluster_sign_ins SET ended = true
		WHERE NOT ended AND grant_id IN (SELECT id FROM hosted_grants WHERE principal = $1)`, principal)

	return err
}

func putClusterSignIn(ctx context.Context, db execer, grantID string, sealed []byte) error {
	_, err := db.Exec(ctx, `
		INSERT INTO hosted_cluster_sign_ins (grant_id, sealed) VALUES ($1, $2)
		ON CONFLICT (grant_id) DO UPDATE SET sealed = EXCLUDED.sealed`, grantID, sealed)

	return err
}

func deleteClusterSignIn(ctx context.Context, db execer, grantID string) error {
	_, err := db.Exec(ctx, `DELETE FROM hosted_cluster_sign_ins WHERE grant_id = $1`, grantID)

	return err
}

type clusterSignInHolder struct {
	GrantID   string
	Principal string
	Ended     bool
}

func (s *store) clusterSignInHolders(ctx context.Context) ([]clusterSignInHolder, error) {
	rows, err := s.db.Query(ctx, `
		SELECT c.grant_id, g.principal, c.ended FROM hosted_cluster_sign_ins c JOIN hosted_grants g ON g.id = c.grant_id`)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, pgx.RowToStructByPos[clusterSignInHolder])
}

func (s *store) recordUse(ctx context.Context, grantID, operation, userAgent string, failed, denied bool) error {
	outcome := "ok"
	if denied {
		outcome = "denied"
	} else if failed {
		outcome = "error"
	}

	_, err := s.db.Exec(ctx, `
		WITH touched AS (UPDATE hosted_grants SET last_used_at = now() WHERE id = $1 RETURNING principal, product, agent_name),
		logged AS (
			INSERT INTO hosted_events (kind, principal, grant_id, product, agent_name, operation, outcome, detail)
			SELECT '`+eventCall+`', principal, $1, product, agent_name, $4, $5,
				jsonb_strip_nulls(jsonb_build_object('user_agent', NULLIF($6::text, ''))) FROM touched)
		INSERT INTO hosted_usage (grant_id, day, calls, errors, denied) VALUES ($1, current_date, 1, $2, $3)
		ON CONFLICT (grant_id, day) DO UPDATE SET
			calls = hosted_usage.calls + 1, errors = hosted_usage.errors + $2, denied = hosted_usage.denied + $3`,
		grantID, boolInt(failed), boolInt(denied), operation, outcome, truncate(userAgent, maxRecordedUserAgent))

	return err
}

const maxRecordedUserAgent = 256

func truncate(s string, limit int) string {
	if len(s) > limit {
		s = s[:limit]
	}

	return strings.ToValidUTF8(s, "")
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

const (
	authPending  = "pending"
	authApproved = "approved"
	authDenied   = "denied"
)

const authRequestColumns = `data, status, COALESCE(principal, ''), COALESCE(grant_id, ''), code_hash`

func (s *store) putAuthRequest(ctx context.Context, req *authRequest) error {
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}

	_, err = s.db.Exec(ctx, `INSERT INTO hosted_auth_requests (id, data, expires_at) VALUES ($1, $2, $3)`, req.ID, data, req.ExpiresAt)

	return err
}

func (s *store) getAuthRequest(ctx context.Context, id string) (*authRequest, error) {
	return scanAuthRequest(s.db.QueryRow(ctx, `SELECT `+authRequestColumns+` FROM hosted_auth_requests WHERE id = $1 AND expires_at > now()`, id))
}

func (s *store) authRequestByCode(ctx context.Context, codeHash []byte) (*authRequest, error) {
	return scanAuthRequest(s.db.QueryRow(ctx, `
		SELECT `+authRequestColumns+` FROM hosted_auth_requests
		WHERE code_hash = $1 AND status = 'approved' AND expires_at > now()`, codeHash))
}

func scanAuthRequest(row pgx.Row) (*authRequest, error) {
	var (
		data []byte
		req  authRequest
	)

	if err := row.Scan(&data, &req.Status, &req.Principal, &req.GrantID, &req.codeHash); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound
		}

		return nil, err
	}

	status, principal, grantID, codeHash := req.Status, req.Principal, req.GrantID, req.codeHash
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, err
	}

	req.Status, req.Principal, req.GrantID, req.codeHash = status, principal, grantID, codeHash

	return &req, nil
}

func (s *store) approveAuthRequest(ctx context.Context, req *authRequest, g grantRecord) error {
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}

	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := insertGrant(ctx, tx, g); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `
			UPDATE hosted_auth_requests SET status = 'approved', principal = $2, grant_id = $3, data = $4
			WHERE id = $1 AND status = 'pending' AND expires_at > now()`, req.ID, g.Principal, g.ID, data)
		if err == nil && tag.RowsAffected() == 0 {
			return errNotFound
		}

		return err
	})
}

func (s *store) denyAuthRequest(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE hosted_auth_requests SET status = 'denied'
		WHERE id = $1 AND status = 'pending' AND expires_at > now()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) takeDeniedAuthRequest(ctx context.Context, id string) (*authRequest, error) {
	return scanAuthRequest(s.db.QueryRow(ctx, `
		DELETE FROM hosted_auth_requests WHERE id = $1 AND status = 'denied' AND expires_at > now()
		RETURNING `+authRequestColumns, id))
}

func (s *store) saveAuthCode(ctx context.Context, id string, codeHash []byte, expires time.Time) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE hosted_auth_requests SET code_hash = $2, expires_at = LEAST(expires_at, $3)
		WHERE id = $1 AND status = 'approved' AND code_hash IS NULL AND expires_at > now()`, id, codeHash, expires)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}

	return err
}

func (s *store) deleteAuthRequest(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM hosted_auth_requests WHERE id = $1`, id)

	return err
}

type tokenIssue struct {
	AccessID      string
	AccessExpires time.Time
	Refresh       *refreshRecord
}

type consumeFunc func(ctx context.Context, tx pgx.Tx) (string, error)

func consumeAuthCode(codeHash []byte) consumeFunc {
	return func(ctx context.Context, tx pgx.Tx) (string, error) {
		return scanGrantID(tx.QueryRow(ctx, `
			DELETE FROM hosted_auth_requests
			WHERE code_hash = $1 AND status = 'approved' AND expires_at > now()
			RETURNING COALESCE(grant_id, '')`, codeHash), errNotFound)
	}
}

func consumeDeviceCode(deviceHash []byte, clientID string) consumeFunc {
	return func(ctx context.Context, tx pgx.Tx) (string, error) {
		return scanGrantID(tx.QueryRow(ctx, `
			DELETE FROM hosted_device_codes
			WHERE device_hash = $1 AND client_id = $2 AND decided_at IS NOT NULL AND NOT denied AND expires_at > now()
			RETURNING COALESCE(grant_id, '')`, deviceHash, clientID), errNotFound)
	}
}

func consumeRefreshToken(hash []byte, grantID string) consumeFunc {
	return func(ctx context.Context, tx pgx.Tx) (string, error) {
		return scanGrantID(tx.QueryRow(ctx, `
			UPDATE hosted_refresh_tokens SET used_at = now()
			WHERE token_hash = $1 AND grant_id = $2 AND used_at IS NULL
			RETURNING grant_id`, hash, grantID), errRefreshReused)
	}
}

func scanGrantID(row pgx.Row, missing error) (string, error) {
	var grantID string

	err := row.Scan(&grantID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && grantID == "") {
		return "", missing
	}

	return grantID, err
}

func (s *store) issueTokens(ctx context.Context, consume consumeFunc, t tokenIssue) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		grantID, err := consume(ctx, tx)
		if err != nil {
			return err
		}

		var active bool

		err = tx.QueryRow(ctx, `
			SELECT true FROM hosted_grants g JOIN hosted_users u ON u.principal = g.principal
			WHERE g.id = $1 AND g.revoked_at IS NULL AND g.epoch = u.epoch
			FOR SHARE OF g`, grantID).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) {
			return errGrantInactive
		}

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO hosted_access_tokens (id, grant_id, expires_at) VALUES ($1, $2, $3)`,
			t.AccessID, grantID, t.AccessExpires); err != nil {
			return err
		}

		if r := t.Refresh; r != nil {
			_, err = tx.Exec(ctx, `
				INSERT INTO hosted_refresh_tokens (token_hash, grant_id, family, amr, auth_time) VALUES ($1, $2, $3, $4, $5)`,
				r.Hash, grantID, r.Family, nonNil(r.AMR), r.AuthTime)
		}

		return err
	})
}

type accessTokenRecord struct {
	GrantID string
}

func (s *store) accessToken(ctx context.Context, id string) (accessTokenRecord, error) {
	var t accessTokenRecord

	err := s.db.QueryRow(ctx, `SELECT grant_id FROM hosted_access_tokens WHERE id = $1 AND expires_at > now()`, id).
		Scan(&t.GrantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errNotFound
	}

	return t, err
}

func (s *store) deleteAccessToken(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM hosted_access_tokens WHERE id = $1`, id)

	return err
}

type refreshRecord struct {
	Hash     []byte
	GrantID  string
	Family   string
	AMR      []string
	AuthTime time.Time
	Used     bool
}

func (s *store) getRefreshToken(ctx context.Context, hash []byte) (refreshRecord, error) {
	r := refreshRecord{Hash: hash}

	var usedAt *time.Time

	err := s.db.QueryRow(ctx, `SELECT grant_id, family, amr, auth_time, used_at FROM hosted_refresh_tokens WHERE token_hash = $1`, hash).
		Scan(&r.GrantID, &r.Family, &r.AMR, &r.AuthTime, &usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound
	}

	r.Used = usedAt != nil

	return r, err
}

func (s *store) revokeRefreshFamily(ctx context.Context, family string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_refresh_tokens SET used_at = COALESCE(used_at, now()) WHERE family = $1`, family)

	return err
}

type deviceRecord struct {
	DeviceHash   []byte
	UserCodeHash []byte
	WaitID       string
	ClientID     string
	AgentName    string
	Scopes       []string
	ExpiresAt    time.Time
	Principal    string
	GrantID      string
	Denied       bool
	Decided      bool
}

const deviceColumns = `device_hash, user_code_hash, wait_id, client_id, agent_name, scopes, expires_at,
	COALESCE(principal, ''), COALESCE(grant_id, ''), denied, decided_at IS NOT NULL`

func scanDevice(row pgx.Row) (deviceRecord, error) {
	var d deviceRecord

	err := row.Scan(&d.DeviceHash, &d.UserCodeHash, &d.WaitID, &d.ClientID, &d.AgentName, &d.Scopes, &d.ExpiresAt,
		&d.Principal, &d.GrantID, &d.Denied, &d.Decided)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errNotFound
	}

	return d, err
}

func (s *store) putDevice(ctx context.Context, d deviceRecord) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO hosted_device_codes (device_hash, user_code_hash, wait_id, client_id, agent_name, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		d.DeviceHash, d.UserCodeHash, d.WaitID, d.ClientID, d.AgentName, nonNil(d.Scopes), d.ExpiresAt)

	return err
}

func (s *store) setDeviceAgentName(ctx context.Context, deviceHash []byte, name string) error {
	_, err := s.db.Exec(ctx, `UPDATE hosted_device_codes SET agent_name = $2 WHERE device_hash = $1 AND decided_at IS NULL`, deviceHash, name)

	return err
}

func (s *store) deviceByDeviceHash(ctx context.Context, deviceHash []byte) (deviceRecord, error) {
	return scanDevice(s.db.QueryRow(ctx, `SELECT `+deviceColumns+` FROM hosted_device_codes WHERE device_hash = $1`, deviceHash))
}

func (s *store) deviceByUserCodeHash(ctx context.Context, userCodeHash []byte) (deviceRecord, error) {
	return scanDevice(s.db.QueryRow(ctx, `SELECT `+deviceColumns+` FROM hosted_device_codes WHERE user_code_hash = $1`, userCodeHash))
}

func (s *store) deviceDecided(ctx context.Context, waitID string) (bool, error) {
	var decided bool

	err := s.db.QueryRow(ctx, `SELECT decided_at IS NOT NULL FROM hosted_device_codes WHERE wait_id = $1`, waitID).Scan(&decided)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}

	return decided, err
}

func (s *store) decideDevice(ctx context.Context, userCodeHash []byte, principal string, grant *grantRecord) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		grantID := ""

		if grant != nil {
			if err := insertGrant(ctx, tx, *grant); err != nil {
				return err
			}

			grantID = grant.ID
		}

		tag, err := tx.Exec(ctx, `
			UPDATE hosted_device_codes SET principal = $2, grant_id = NULLIF($3, ''), denied = $4, decided_at = now()
			WHERE user_code_hash = $1 AND decided_at IS NULL AND expires_at > now()`, userCodeHash, principal, grantID, grant == nil)
		if err == nil && tag.RowsAffected() == 0 {
			return errNotFound
		}

		return err
	})
}

const (
	unusedClientRetention = 24 * time.Hour
	eventRetention        = 90 * 24 * time.Hour
	eventExpiryBatch      = 5000
)

func (s *store) gc(ctx context.Context, idleExpiry, retention time.Duration) error {
	now := time.Now()
	idleCutoff := now.Add(-idleExpiry)
	endedCutoff := now.Add(-retention)
	idleEndedCutoff := idleCutoff.Add(-retention)

	statements := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM hosted_auth_requests WHERE expires_at <= now()`, nil},
		{`DELETE FROM hosted_device_codes WHERE expires_at <= now()`, nil},
		{`DELETE FROM hosted_sessions WHERE expires_at <= now()`, nil},
		{`DELETE FROM hosted_sessions s USING hosted_users u WHERE u.principal = s.principal AND s.epoch <> u.epoch`, nil},
		{`DELETE FROM hosted_access_tokens WHERE expires_at <= now()`, nil},
		{`DELETE FROM hosted_access_tokens a USING hosted_grants g WHERE g.id = a.grant_id AND g.revoked_at IS NOT NULL`, nil},
		{`
			DELETE FROM hosted_refresh_tokens r USING hosted_grants g, hosted_users u
			WHERE g.id = r.grant_id AND u.principal = g.principal
				AND (g.revoked_at IS NOT NULL OR g.epoch <> u.epoch OR COALESCE(g.last_used_at, g.created_at) <= $1)`,
			[]any{idleCutoff}},
		{`
			DELETE FROM hosted_grants
			WHERE revoked_at <= $1 OR (revoked_at IS NULL AND COALESCE(last_used_at, created_at) <= $2)`,
			[]any{endedCutoff, idleEndedCutoff}},
		{`
			DELETE FROM hosted_clients c
			WHERE c.kind = 'registered' AND c.created_at <= $1
				AND NOT EXISTS (SELECT 1 FROM hosted_grants g WHERE g.client_id = c.id)`,
			[]any{now.Add(-unusedClientRetention)}},
	}

	for _, st := range statements {
		if _, err := s.db.Exec(ctx, st.sql, st.args...); err != nil {
			return err
		}
	}

	return s.expireEvents(ctx, now.Add(-eventRetention))
}

func (s *store) expireEvents(ctx context.Context, cutoff time.Time) error {
	for {
		tag, err := s.db.Exec(ctx, `
			DELETE FROM hosted_events WHERE id IN (
				SELECT id FROM hosted_events WHERE at <= $1 ORDER BY id LIMIT $2)`, cutoff, eventExpiryBatch)
		if err != nil || tag.RowsAffected() < eventExpiryBatch {
			return err
		}
	}
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}

	return values
}
