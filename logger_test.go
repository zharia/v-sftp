package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInitLoggerCreatesParentAndWritesValidJSON(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "nested", "logs", "sftp.log")
	t.Setenv("LOG_PATH", logPath)
	t.Setenv("LOG_LEVEL", "info")

	logger, err := initLogger()
	if err != nil { t.Fatalf("initLogger: %v", err) }
	logger.Infow("structured-log-test", "event", "acceptance", "sequence", 7)
	if err := logger.Sync(); err != nil { t.Fatalf("sync logger: %v", err) }

	data, err := os.ReadFile(logPath)
	if err != nil { t.Fatalf("read log file: %v", err) }
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("log record is not valid JSON: %v; content=%q", err, data)
	}
	if record["msg"] != "structured-log-test" || record["event"] != "acceptance" || record["sequence"] != float64(7) {
		t.Fatalf("unexpected structured log record: %#v", record)
	}
	if _, ok := record["ts"]; !ok { t.Fatalf("structured log lacks timestamp: %#v", record) }
}
