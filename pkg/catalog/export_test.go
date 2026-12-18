package catalog

import (
	"testing"
	"time"
)

func SetRenderLimits(t *testing.T, timeout time.Duration, output int64) {
	t.Helper()

	oldTimeout, oldOutput := renderTimeout, outputLimit
	renderTimeout, outputLimit = timeout, output

	t.Cleanup(func() { renderTimeout, outputLimit = oldTimeout, oldOutput })
}
