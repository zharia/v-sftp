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
	"sync"
	"time"
)

const maxRequestBytes = 4096

type Snapshot struct {
	ActiveConnections int       `json:"active_connections"`
	ObservedAt        time.Time `json:"observed_at"`
}

type request struct {
	Operation string `json:"operation"`
}

type response struct {
	Snapshot *Snapshot `json:"snapshot,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type Server struct {
	listener net.Listener
	path     string
	closeOnce sync.Once
	wg       sync.WaitGroup
}

func Listen(path string, snapshot func() Snapshot) (*Server, error) {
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
				if req.Operation != "snapshot" {
					_ = json.NewEncoder(conn).Encode(response{Error: "unsupported operation"})
					return
				}
				value := snapshot()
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
	if err != nil {
		return result, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err := json.NewEncoder(conn).Encode(request{Operation: "snapshot"}); err != nil {
		return result, err
	}
	if err := json.NewDecoder(io.LimitReader(conn, maxRequestBytes)).Decode(&struct {
		Snapshot *Snapshot `json:"snapshot"`
		Error string `json:"error"`
	}{ }); err != nil {
		return result, err
	}
	// Decode again through a concrete envelope to retain a useful server error.
	return fetchResponse(ctx, path)
}

func fetchResponse(ctx context.Context, path string) (Snapshot, error) {
	var result Snapshot
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil { return result, err }
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok { _ = conn.SetDeadline(deadline) }
	if err := json.NewEncoder(conn).Encode(request{Operation: "snapshot"}); err != nil { return result, err }
	var reply response
	if err := json.NewDecoder(io.LimitReader(conn, maxRequestBytes)).Decode(&reply); err != nil { return result, err }
	if reply.Error != "" { return result, errors.New(reply.Error) }
	if reply.Snapshot == nil { return result, errors.New("empty admin control response") }
	return *reply.Snapshot, nil
}
