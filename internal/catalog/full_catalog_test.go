package catalog

import (
	"runtime"
	"testing"
)

// fullCatalogSlots bounds the tests that open the full embedded catalog at the
// same time. Under the race detector, each one uses about one core and adds
// 0.5 GB to 3 GB to a peak footprint of about 7 GB. The width keeps one core
// free for the race and garbage-collector work: 2 on the 3-core, 7 GB macOS
// runner, and 3 on a 4-core, 16 GB runner. The width is at most 4, because
// the speed gain per slot decreases and the memory increases. The width does
// not change with -parallel.
var fullCatalogSlots = make(chan struct{}, min(max(runtime.GOMAXPROCS(0)-1, 1), 4))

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
