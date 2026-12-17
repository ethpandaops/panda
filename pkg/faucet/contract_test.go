package faucet

import (
	"context"
	"math/big"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

type recordedTransport map[string][]byte

func (r recordedTransport) Do(_ context.Context, _, path string, _ []byte) ([]byte, int, error) {
	return r[path], 200, nil
}

func TestClaimLimitsReadARecordedFaucetConfig(t *testing.T) {
	config, err := os.ReadFile("testdata/powfaucet_hoodi_config.json")
	require.NoError(t, err)

	client := NewWithTransport(recordedTransport{"/api/getFaucetConfig?session=s": config})

	minClaim, maxClaim, err := client.claimLimits(context.Background(), "s")
	require.NoError(t, err)
	require.Equal(t, big.NewInt(100_000_000_000_000_000), minClaim)
	require.Equal(t, "33000000000000000000", maxClaim.String())
}
