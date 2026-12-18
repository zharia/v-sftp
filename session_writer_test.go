package main

import (
	"errors"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

type failedCommitWriter struct { aborted bool }

func (*failedCommitWriter) WriteAt([]byte, int64) (int, error) { return 0, nil }
func (*failedCommitWriter) ReadAt([]byte, int64) (int, error) { return 0, nil }
func (*failedCommitWriter) Append([]byte) (int, error) { return 0, nil }
func (*failedCommitWriter) Truncate(int64) error { return nil }
func (*failedCommitWriter) Sync() error { return nil }
func (*failedCommitWriter) SetMetadata(storage.MetadataUpdate) error { return nil }
func (*failedCommitWriter) State() storage.WriterState { return storage.WriterState{Active: true} }
func (w *failedCommitWriter) Abort() error { w.aborted = true; return nil }
func (*failedCommitWriter) Close() error { return errors.New("simulated commit failure") }

func TestSessionWriterAbortsAndUntracksFailedPublication(t *testing.T) {
	handler := &SftpHandler{writers: make(map[*sessionWriter]struct{})}
	underlying := &failedCommitWriter{}
	writer := handler.trackWriter(underlying, "failed.bin")
	if err := writer.Close(); err == nil {
		t.Fatal("failed publication unexpectedly succeeded")
	}
	if !underlying.aborted {
		t.Fatal("failed publication was not aborted")
	}
	handler.writerMu.Lock()
	remaining := len(handler.writers)
	handler.writerMu.Unlock()
	if remaining != 0 {
		t.Fatalf("%d failed writers remain tracked after close", remaining)
	}
}
