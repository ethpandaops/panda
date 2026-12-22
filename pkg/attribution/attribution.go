// Package attribution carries untrusted caller labels for auditing only.
// Callers must never use them to authorize requests.
package attribution

import (
	"context"
	"strings"
)

const Header = "X-Panda-On-Behalf-Of"

const EnvVar = "PANDA_ON_BEHALF_OF"

type contextKey struct{}

func WithValue(ctx context.Context, value string) context.Context {
	value = strings.TrimSpace(value)
	if value == "" {
		return ctx
	}

	return context.WithValue(ctx, contextKey{}, value)
}

func FromContext(ctx context.Context) string {
	value, _ := ctx.Value(contextKey{}).(string)
	return value
}
