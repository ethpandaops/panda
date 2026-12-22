package cli

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err = serverOperation(ctx, "clickhouse.query_raw", map[string]any{"sql": "SELECT 1"})

	var unreachable *serverUnreachableError
	require.ErrorAs(t, err, &unreachable)
	require.NoError(t, ctx.Err(), "the request should fail on its own, not at the test deadline")
}

func TestServerRequestOutlastsProbesWhileServerAnswersHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}

		time.Sleep(serverProbeInterval + serverProbeTimeout + time.Second)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	var target map[string]string
	require.NoError(t, serverGetJSON(context.Background(), "/api/v1/slow", nil, &target))
	assert.Equal(t, "ok", target["status"])
}
