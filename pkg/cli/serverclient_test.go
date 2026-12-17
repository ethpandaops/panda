package cli

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setServerProbe(t *testing.T, interval, timeout time.Duration) {
	t.Helper()

	originalInterval, originalTimeout := serverProbeInterval, serverProbeTimeout
	serverProbeInterval, serverProbeTimeout = interval, timeout

	t.Cleanup(func() { serverProbeInterval, serverProbeTimeout = originalInterval, originalTimeout })
}

func TestServerRequestFailsWhenServerAcceptsButNeverAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		var held []net.Conn
		for {
			conn, err := listener.Accept()
			if err != nil {
				for _, c := range held {
					_ = c.Close()
				}

				return
			}

			held = append(held, conn)
		}
	}()

	setClientConfig(t, "http://"+listener.Addr().String())
	setServerProbe(t, 50*time.Millisecond, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err = serverOperation(ctx, "clickhouse.query_raw", map[string]any{"sql": "SELECT 1"})

	var unreachable *serverUnreachableError
	require.ErrorAs(t, err, &unreachable)
	require.NoError(t, ctx.Err(), "the request should fail on its own, not at the test deadline")
	assert.Contains(t, err.Error(), "stopped answering")
	assert.Contains(t, err.Error(), "panda upgrade")
	assert.Contains(t, err.Error(), "panda server start")
}

func TestServerRequestOutlastsProbesWhileServerAnswersHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}

		time.Sleep(500 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	setClientConfig(t, server.URL)
	setServerProbe(t, 20*time.Millisecond, 100*time.Millisecond)

	var target map[string]string
	require.NoError(t, serverGetJSON(context.Background(), "/api/v1/slow", nil, &target))
	assert.Equal(t, "ok", target["status"])
}

func TestServerRequestNamesRecoveryWhenNothingListens(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := listener.Addr().String()
	require.NoError(t, listener.Close())

	setClientConfig(t, "http://"+addr)

	err = serverGetJSON(context.Background(), "/api/v1/datasources", nil, &map[string]any{})

	var unreachable *serverUnreachableError
	require.True(t, errors.As(err, &unreachable), "got %v", err)
	assert.Contains(t, err.Error(), "connection refused")
	assert.Contains(t, err.Error(), "panda server start")
}

func TestServerRecoveryHintForRemoteServerNamesNoLocalCommands(t *testing.T) {
	t.Parallel()

	hint := serverRecoveryHint("https://panda.example.com")

	assert.NotContains(t, hint, "panda server")
	assert.Contains(t, hint, "server URL")
}
