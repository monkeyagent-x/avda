package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkLocalSearch(b *testing.B) {
	root := b.TempDir()
	// Populate a realistic media library with 300 actor folders x 5 files = 1,500 entries.
	for actor := 0; actor < 300; actor++ {
		dir := filepath.Join(root, fmt.Sprintf("actor-%03d", actor))
		if err := os.MkdirAll(dir, 0755); err != nil {
			b.Fatal(err)
		}
		for work := 0; work < 5; work++ {
			code := fmt.Sprintf("SNOS-%03d%d", actor, work)
			p := filepath.Join(dir, code+".mp4")
			if err := os.WriteFile(p, nil, 0644); err != nil {
				b.Fatal(err)
			}
		}
	}
	adapter := NewLocalAdapterWithRootKeys([]string{root}, []string{"library"}, []string{"library"})
	ctx := context.Background()
	// Warm once so index-based implementations measure steady-state search latency.
	if items, err := adapter.Search(ctx, "SNOS-1503", 20); err != nil || len(items) != 1 {
		b.Fatalf("warmup failed: items=%d err=%v", len(items), err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		items, err := adapter.Search(ctx, "SNOS-1503", 20)
		if err != nil || len(items) != 1 {
			b.Fatalf("search failed: items=%d err=%v", len(items), err)
		}
	}
}
