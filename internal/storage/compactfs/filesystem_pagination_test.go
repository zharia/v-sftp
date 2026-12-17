package compactfs

import (
	"context"
	"fmt"
	"testing"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
)

// TestFilesystemListPaginationBoundaries guards the adapter's exclusive
// cursor progression at and around its 256-entry page boundary. The deadline
// turns a non-progressing continuation loop into a bounded, diagnostic failure.
func TestFilesystemListPaginationBoundaries(t *testing.T) {
	for _, count := range []int{0, 1, 255, 256, 257, 512, 513} {
		t.Run(fmt.Sprintf("entries-%d", count), func(t *testing.T) {
			_, filesystem := newTestFilesystem(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			if err := filesystem.Mkdir(ctx, "listing", 0o755); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < count; i++ {
				name := fmt.Sprintf("listing/entry-%06d", i)
				writer, err := filesystem.BeginWrite(ctx, name, storage.WriteOptions{Mode: 0o644})
				if err != nil {
					t.Fatalf("create entry %d: %v", i, err)
				}
				if err := writer.Close(); err != nil {
					t.Fatalf("publish entry %d: %v", i, err)
				}
			}

			entries, err := filesystem.List(ctx, "listing")
			if err != nil {
				t.Fatalf("list %d entries (deadline=%v): %v", count, ctx.Err(), err)
			}
			if len(entries) != count {
				t.Fatalf("listed %d entries, want %d", len(entries), count)
			}
		})
	}
}
