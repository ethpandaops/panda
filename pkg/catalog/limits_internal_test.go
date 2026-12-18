package catalog

import (
	"testing"
	"time"
)

func TestRenderLimitsStayTight(t *testing.T) {
	if renderTimeout > 10*time.Second || outputLimit > 64<<20 {
		t.Fatalf("a render may run for %s and build %d bytes; keep it to 10s and 64 MiB", renderTimeout, outputLimit)
	}
}
