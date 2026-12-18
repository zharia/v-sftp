// Package admincontrol exposes the versioned local management protocol and
// backward-compatible telemetry operations over a permission-restricted Unix socket.
package admincontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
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
	path string
	closeOnce sync.Once
	closeErr error
	wg sync.WaitGroup
	management ManagementService
	audit AuditFunc
	requestMu sync.Mutex
	requestCache map[string]cachedResponse
	requestOrder []string
}


func sortConnections(connections []ConnectionSummary) {
	sort.Slice(connections, func(i, j int) bool {
		if connections[i].ConnectedAt.Equal(connections[j].ConnectedAt) {
			return connections[i].RemoteAddr < connections[j].RemoteAddr
		}
		return connections[i].ConnectedAt.Before(connections[j].ConnectedAt)
	})
}


func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("admin control path exists and is not a Unix socket; refusing to replace it")
	}

	conn, dialErr := net.DialTimeout("unix", path, 150*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		return errors.New("admin control socket is already active")
	}
	if !errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, os.ErrNotExist) {
		return fmt.Errorf("cannot establish whether admin control socket is stale: %w", dialErr)
	}

	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return errors.New("admin control socket changed during stale-socket check; refusing to remove it")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale admin control socket: %w", err)
	}
	return nil
}

func Listen(path string, snapshot func() Snapshot, logPath string) (*Server, error) {
	return listen(path, snapshot, logPath, nil, nil)
}

func ListenWithManagement(path string, snapshot func() Snapshot, logPath string, service ManagementService, audit AuditFunc) (*Server, error) {
	if service == nil { return nil, errors.New("management service is required") }
	return listen(path, snapshot, logPath, service, audit)
}

func secureSocketPath(path string) (string, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve admin control socket path: %w", err)
	}
	parent := filepath.Dir(absolutePath)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", fmt.Errorf("create admin control socket directory: %w", err)
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("canonicalise admin control socket directory: %w", err)
	}
	info, err := os.Lstat(parent)
	if err != nil {
		return "", fmt.Errorf("inspect admin control socket directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("admin control socket parent is not a real directory")
	}
	if info.Mode().Perm()&0022 != 0 {
		return "", fmt.Errorf("admin control socket directory %q is group- or world-writable (%04o)", parent, info.Mode().Perm())
	}
	return filepath.Join(parent, filepath.Base(absolutePath)), nil
}

func listen(path string, snapshot func() Snapshot, logPath string, service ManagementService, audit AuditFunc) (*Server, error) {
	if path == "" || snapshot == nil {
		return nil, errors.New("admin control socket path and snapshot provider are required")
	}
	path, err := secureSocketPath(path)
	if err != nil {
		return nil, err
	}
	if err := removeStaleSocket(path); err != nil {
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
	s := &Server{listener: listener, path: path, management: service, audit: audit, requestCache: make(map[string]cachedResponse)}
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
				if err := s.serveConnection(conn, logPath, snapshot); err != nil {
					_ = json.NewEncoder(conn).Encode(response{Error: "request failed"})
				}
			}()
		}
	}()
	return s, nil
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.listener.Close()
		s.wg.Wait()
		removeErr := os.Remove(s.path)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			s.closeErr = errors.Join(s.closeErr, removeErr)
		}
	})
	return s.closeErr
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
