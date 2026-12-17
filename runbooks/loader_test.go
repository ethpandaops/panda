package runbooks

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoad(t *testing.T) {
	runbooks, err := Load()
	require.NoError(t, err)
	require.NotEmpty(t, runbooks, "expected at least one runbook to be loaded")

	// Verify all runbooks have required fields.
	for _, rb := range runbooks {
		t.Run(rb.FilePath, func(t *testing.T) {
			require.NotEmpty(t, rb.Name, "runbook must have a name")
			require.NotEmpty(t, rb.Description, "runbook must have a description")
			require.NotEmpty(t, rb.Content, "runbook must have content")
			require.NotEmpty(t, rb.FilePath, "runbook must have file path")
		})
	}
}
