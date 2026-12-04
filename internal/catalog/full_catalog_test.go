package catalog

import (
	"runtime"
	"testing"
)

// fullCatalogSlots bounds the tests that open the full embedded catalog at the
// same time. Under the race detector, each one uses about one core and holds
// several gigabytes. Two at a time raised the maximum resident set from 3.5 GB
// to 5.8 GB at three CPUs, so the 3-core, 7 GB macOS runner runs them one at a
// time. The width keeps two cores free for the race and garbage-collector work
// and is at most 4: 1 at three CPUs, 2 at four CPUs, and 4 at six or more. The
// width does not change with -parallel.
var fullCatalogSlots = make(chan struct{}, min(max(runtime.GOMAXPROCS(0)-2, 1), 4))

// parallelFullCatalog runs a test that opens the full embedded catalog in
// parallel with the other such tests, at most cap(fullCatalogSlots) at a time.
// Use it only in a test that owns all of its state. Call it first in the test,
// so that the slot release runs after every cleanup that closes a runtime.
func parallelFullCatalog(t *testing.T) {
	t.Helper()
	t.Parallel()
	fullCatalogSlots <- struct{}{}
	t.Cleanup(func() { <-fullCatalogSlots })
}
