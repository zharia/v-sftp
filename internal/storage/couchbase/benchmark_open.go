//go:build sftpbench && linux && cgo

package couchbase

// OpenBenchmark exposes the durability switch only to the disposable SFTP
// benchmark harness. Production code must use Open, which always enables
// Couchbase Lite Full Sync.
func OpenBenchmark(directory, databaseName string, fullSync bool) (*Engine, error) {
	return open(directory, databaseName, fullSync)
}

func (e *Engine) BenchmarkCommitStats() (batches, writers uint64, maxBatch int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.commitBatchCount, e.committedWriterCount, e.maxCommitBatchSize
}
