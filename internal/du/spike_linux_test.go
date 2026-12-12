//go:build linux

package du

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"
)

// TestSpikeMeasure is the Step 0 measurement. It runs only when DU_SPIKE_ROOT is
// set, so the normal suite never walks a real disk.
func TestSpikeMeasure(t *testing.T) {
	root := os.Getenv("DU_SPIKE_ROOT")
	if root == "" {
		t.Skip("set DU_SPIKE_ROOT to measure")
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	res, err := Scan(context.Background(), root, Options{})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)

	nodes := 0
	flatten(res.Tree, func(*Node) { nodes++ })
	raw, _ := json.Marshal(res.Tree)
	gz := gzipLen(t, raw)
	t.Logf("root=%s mount=%s", root, res.Mount)
	t.Logf("elapsed=%s dirs=%d files=%d skipped=%d", elapsed, res.Dirs, res.Files, res.Skipped)
	t.Logf("bytes(allocated)=%d apparent=%d ratio=%.3f", res.Bytes, res.Apparent, float64(res.Bytes)/float64(max(res.Apparent, 1)))
	t.Logf("stored nodes=%d tree_json=%d tree_gzip=%d", nodes, len(raw), gz)
	t.Logf("heap_alloc_after_scan=%dMiB total_alloc_delta=%dMiB sys=%dMiB",
		after.HeapAlloc>>20, (after.TotalAlloc-before.TotalAlloc)>>20, after.Sys>>20)
	t.Logf("mount_total=%dMiB min_prune=%dMiB", res.MountTotal>>20, (res.MountTotal/1000)>>20)
	t.Logf("owners=%d largest=%d", len(res.Owners), len(res.Largest))
	if os.Getenv("DU_SPIKE_CHILDREN") != "" {
		deep, err := Scan(context.Background(), root, Options{MinBytes: 1, MaxDepth: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range deep.Tree.Children {
			t.Logf("child %s bytes=%d files=%d", c.Path, c.Bytes, c.Files)
		}
	}
}

func gzipLen(t *testing.T, raw []byte) int {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Len()
}
