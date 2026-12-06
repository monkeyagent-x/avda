package store

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func BenchmarkStoreWriteOperations(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	input := json.RawMessage(`{"number":"SNOS-315"}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.CreateOperation(NewOperation{
			Kind:        "metadata.lookup",
			MediaKey:    "SNOS-315",
			Input:       input,
			MaxAttempts: 3,
		}); err != nil {
			b.Fatal(err)
		}
	}
}
