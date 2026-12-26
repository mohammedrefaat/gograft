package origrunner

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDialLoopbackOnly_BlocksDNSRebinding(t *testing.T) {
	lookupNonLoopback := func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	dialer := &net.Dialer{Timeout: time.Second}

	_, err := dialLoopbackOnly(context.Background(), "tcp", "localhost:8080", lookupNonLoopback, dialer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-loopback address")
	assert.Contains(t, err.Error(), "--allow-network")

	_, err = dialLoopbackOnly(context.Background(), "tcp", "8.8.8.8:443", lookupNonLoopback, dialer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-loopback HTTP target")
}
