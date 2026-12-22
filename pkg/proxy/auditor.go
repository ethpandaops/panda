package proxy

import (
	"io"
	"net/http"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/attribution"
	simpleauth "github.com/ethpandaops/panda/pkg/auth"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

const defaultMaxAuditBodyBytes = 64 * 1024

type Auditor struct {
	log             logrus.FieldLogger
	logRequestBody  bool
	logResponseBody bool
	maxBodyBytes    int
}

func NewAuditor(log logrus.FieldLogger, cfg AuditConfig) *Auditor {
	maxBodyBytes := cfg.MaxBodyBytes
	if maxBodyBytes <= 0 {
		maxBodyBytes = defaultMaxAuditBodyBytes
	}

	logRequestBody := cfg.LogRequestBody == nil || *cfg.LogRequestBody

	return &Auditor{
		log:             log.WithField("component", "auditor"),
		logRequestBody:  logRequestBody,
		logResponseBody: cfg.LogResponseBody,
		maxBodyBytes:    maxBodyBytes,
	}
}

func (a *Auditor) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			var reqBody *cappedBuffer
			if a.logRequestBody && r.Body != nil && extractDatasourceType(r.URL.Path) != "workflows" {
				reqBody = &cappedBuffer{limit: a.maxBodyBytes}
				r.Body = readCloser{Reader: io.TeeReader(r.Body, reqBody), Closer: r.Body}
			}

			wrapped := &responseCapture{ResponseWriter: w, statusCode: http.StatusOK}
			if _, mintsToken := handlers.ParseDevnetTokenPath(r.URL.Path); a.logResponseBody && !mintsToken {
				wrapped.bodyCapture = &cappedBuffer{limit: a.maxBodyBytes}
			}

			ctx, decision := withAuthzDecision(r.Context())
			r = r.WithContext(ctx)

			next.ServeHTTP(wrapped, r)

			fields := logrus.Fields{
				"method":          r.Method,
				"path":            r.URL.Path,
				"remote_addr":     r.RemoteAddr,
				"datasource_type": extractDatasourceType(r.URL.Path),
				"status":          wrapped.statusCode,
				"request_bytes":   r.ContentLength,
				"response_bytes":  wrapped.bytesWritten,
				"duration_ms":     time.Since(start).Milliseconds(),
			}

			if proxyUser := GetAuthUser(r.Context()); proxyUser != nil {
				fields["subject"] = proxyUser.Subject
				fields["username"] = proxyUser.Username

				if len(proxyUser.Groups) > 0 {
					fields["groups"] = proxyUser.Groups
				}

				if d := proxyUser.Delegation; d != nil {
					fields["delegation_client"] = d.Client
					fields["delegation_grant"] = d.Grant
					fields["delegation_permissions"] = d.Permissions
				}
			} else if authUser := simpleauth.GetAuthUser(r.Context()); authUser != nil {
				fields["subject"] = authUser.Subject
				fields["username"] = authUser.Username

				if len(authUser.Groups) > 0 {
					fields["groups"] = authUser.Groups
				}
			}

			if decision.Action != "" {
				fields["authz_principal"] = decision.Principal
				fields["authz_action"] = decision.Action
				fields["authz_resource"] = decision.Resource
				fields["authz_allowed"] = decision.Allowed
				fields["authz_policies"] = decision.Policies
			}

			if ds := r.Header.Get(handlers.DatasourceHeader); ds != "" {
				fields["datasource_name"] = ds
			}

			if v := r.Header.Get(attribution.Header); v != "" {
				fields["on_behalf_of"] = v
			}

			if r.URL.RawQuery != "" {
				fields["query_string"] = r.URL.RawQuery
			}

			if ua := r.UserAgent(); ua != "" {
				fields["user_agent"] = ua
			}

			if reqBody != nil && reqBody.len > 0 {
				fields["request_body"] = reqBody.String()
				fields["request_body_truncated"] = reqBody.truncated
			}

			if wrapped.bodyCapture != nil && wrapped.bodyCapture.len > 0 {
				fields["response_body"] = wrapped.bodyCapture.String()
				fields["response_body_truncated"] = wrapped.bodyCapture.truncated
			}

			a.log.WithFields(fields).Info("Audit")
		})
	}
}

type cappedBuffer struct {
	buf       []byte
	limit     int
	len       int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.len += len(p)

	if rem := c.limit - len(c.buf); rem > 0 {
		if len(p) > rem {
			c.buf = append(c.buf, p[:rem]...)
			c.truncated = true
		} else {
			c.buf = append(c.buf, p...)
		}
	} else if len(p) > 0 {
		c.truncated = true
	}

	return len(p), nil
}

func (c *cappedBuffer) String() string {
	return string(c.buf)
}

type readCloser struct {
	io.Reader
	io.Closer
}
