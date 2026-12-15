// Package admincontrol exposes a deliberately small, read-only local control
// plane for the v-sftp administrative TUI.
package admincontrol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxRequestBytes = 4096
const maxLogBytes = 256 * 1024
const maxLogLines = 200
const maxResponseBytes = 2*maxLogBytes + 64*1024

type ConnectionSummary struct {
	Username    string    `json:"username,omitempty"`
	RemoteAddr  string    `json:"remote_addr"`
	ConnectedAt time.Time `json:"connected_at"`
}

type Snapshot struct {
	ActiveConnections int                 `json:"active_connections"`
	Connections       []ConnectionSummary `json:"connections,omitempty"`
	ObservedAt        time.Time           `json:"observed_at"`
}

type request struct {
	Operation string `json:"operation"`
	Limit     int    `json:"limit,omitempty"`
}

type response struct {
	Snapshot *Snapshot `json:"snapshot,omitempty"`
	Logs     []string  `json:"logs,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type Server struct {
	listener net.Listener
	path     string
	closeOnce sync.Once
	wg       sync.WaitGroup
}

func Listen(path string, snapshot func() Snapshot, logPath string) (*Server, error) {
	if path == "" || snapshot == nil {
		return nil, errors.New("admin control socket path and snapshot provider are required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, errors.New("admin control socket path already exists; refusing to replace it")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		_ = os.Remove(path)
		return nil, err
	}
	s := &Server{listener: listener, path: path}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				decoder := json.NewDecoder(io.LimitReader(conn, maxRequestBytes))
				var req request
				if err := decoder.Decode(&req); err != nil {
					_ = json.NewEncoder(conn).Encode(response{Error: "invalid request"})
					return
				}
				if req.Operation == "logs" {
					lines, err := ReadLogTail(logPath, req.Limit)
					if err != nil { _ = json.NewEncoder(conn).Encode(response{Error: "log file unavailable"}); return }
					_ = json.NewEncoder(conn).Encode(response{Logs: lines})
					return
				}
				if req.Operation != "snapshot" {
					_ = json.NewEncoder(conn).Encode(response{Error: "unsupported operation"})
					return
				}
				value := snapshot()
				sort.Slice(value.Connections, func(i, j int) bool {
					if value.Connections[i].ConnectedAt.Equal(value.Connections[j].ConnectedAt) { return value.Connections[i].RemoteAddr < value.Connections[j].RemoteAddr }
					return value.Connections[i].ConnectedAt.Before(value.Connections[j].ConnectedAt)
				})
				if value.ObservedAt.IsZero() {
					value.ObservedAt = time.Now().UTC()
				}
				_ = json.NewEncoder(conn).Encode(response{Snapshot: &value})
			}()
		}
	}()
	return s, nil
}

func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		err = s.listener.Close()
		s.wg.Wait()
		removeErr := os.Remove(s.path)
		if err == nil && removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = removeErr
		}
	})
	return err
}

func Fetch(ctx context.Context, path string) (Snapshot, error) {
	var result Snapshot
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil { return result, err }
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok { _ = conn.SetDeadline(deadline) }
	if err := json.NewEncoder(conn).Encode(request{Operation: "snapshot"}); err != nil { return result, err }
	var reply response
	if err := json.NewDecoder(io.LimitReader(conn, maxResponseBytes)).Decode(&reply); err != nil { return result, err }
	if reply.Error != "" { return result, errors.New(reply.Error) }
	if reply.Snapshot == nil { return result, errors.New("empty admin control response") }
	return *reply.Snapshot, nil
}

func ReadLogTail(path string, limit int) ([]string, error) {
	if limit <= 0 || limit > maxLogLines { limit = maxLogLines }
	file, err := os.Open(path)
	if err != nil { return nil, err }
	defer file.Close()
	info, err := file.Stat()
	if err != nil { return nil, err }
	start := int64(0)
	if info.Size() > maxLogBytes { start = info.Size() - maxLogBytes }
	if _, err := file.Seek(start, 0); err != nil { return nil, err }
	data, err := io.ReadAll(io.LimitReader(file, maxLogBytes))
	if err != nil { return nil, err }
	lines := strings.Split(string(data), "\n")
	if start > 0 && len(lines) > 0 { lines = lines[1:] }
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" { result = append(result, line) }
	}
	if len(result) > limit { result = result[len(result)-limit:] }
	return result, nil
}

func FetchLogs(ctx context.Context, path string, limit int) ([]string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil { return nil, err }
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok { _ = conn.SetDeadline(deadline) }
	if err := json.NewEncoder(conn).Encode(request{Operation: "logs", Limit: limit}); err != nil { return nil, err }
	var reply response
	if err := json.NewDecoder(io.LimitReader(conn, maxResponseBytes)).Decode(&reply); err != nil { return nil, err }
	if reply.Error != "" { return nil, errors.New(reply.Error) }
	return reply.Logs, nil
}
