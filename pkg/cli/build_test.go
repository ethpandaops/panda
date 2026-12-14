package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/serverapi"
)

func TestBuildPRSendsPullRequestHead(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want serverapi.BuildTriggerRequest
	}{
		{
			name: "no tag unless one is given",
			args: []string{"--pr", "10265"},
			want: serverapi.BuildTriggerRequest{Client: "lodestar", Ref: "refs/pull/10265/head"},
		},
		{
			name: "an explicit tag is kept",
			args: []string{"--pr", "10265", "--tag", "my-tag"},
			want: serverapi.BuildTriggerRequest{Client: "lodestar", Ref: "refs/pull/10265/head", DockerTag: "my-tag"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got serverapi.BuildTriggerRequest

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/build/trigger" {
					http.NotFound(w, r)
					return
				}

				require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
				require.NoError(t, json.NewEncoder(w).Encode(serverapi.BuildTriggerResponse{Client: got.Client}))
			}))
			defer server.Close()

			setClientConfig(t, server.URL)
			setOutputFormat(t, "text")
			resetBuildFlags(t)

			cmd := testCommand()
			cmd.Flags().AddFlagSet(buildCmd.Flags())
			require.NoError(t, cmd.Flags().Parse(tt.args))

			captureStdout(t, func() {
				require.NoError(t, runBuild(cmd, []string{"lodestar"}))
			})

			assert.Equal(t, tt.want, got)
		})
	}
}

func resetBuildFlags(t *testing.T) {
	t.Helper()

	reset := func() {
		buildRef, buildRepo, buildDockerTag, buildPR, buildWait = "", "", "", 0, false

		for _, name := range []string{"ref", "repo", "tag", "pr", "wait"} {
			buildCmd.Flags().Lookup(name).Changed = false
		}
	}

	reset()
	t.Cleanup(reset)
}
