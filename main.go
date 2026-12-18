package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/joho/godotenv"

	"codelabs.co.zm/v-sftp/adminui"
	"codelabs.co.zm/v-sftp/internal/admincontrol"
	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"

)

const (
	maxConcurrentSSHConnections = 256
	rawWritebackShardDescriptorsPerVolume = 256
	otherDescriptorsPerVolume = 2
	serviceDescriptorReserve = 512
)

func requiredProcessFileLimit(maxOpenVolumes int) (uint64, error) {
	if maxOpenVolumes <= 0 {
		return 0, errors.New("open-volume limit must be positive")
	}
	perVolume := uint64(rawWritebackShardDescriptorsPerVolume + otherDescriptorsPerVolume)
	reserve := uint64(maxConcurrentSSHConnections + serviceDescriptorReserve)
	maxUint := ^uint64(0)
	if reserve > maxUint || uint64(maxOpenVolumes) > (maxUint-reserve)/perVolume {
		return 0, errors.New("open-volume descriptor budget overflows uint64")
	}
	return uint64(maxOpenVolumes)*perVolume + reserve, nil
}

func validateProcessFileLimit(maxOpenVolumes int, softLimit uint64) error {
	required, err := requiredProcessFileLimit(maxOpenVolumes)
	if err != nil { return err }
	if softLimit < required {
		return fmt.Errorf("process open-file soft limit %d is below required budget %d for %d account volumes; raise RLIMIT_NOFILE (systemd LimitNOFILE/container runtime nofile) or reduce FILESYSTEM_MAX_OPEN_VOLUMES", softLimit, required, maxOpenVolumes)
	}
	return nil
}

func processOpenFileSoftLimit() (uint64, error) {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return 0, fmt.Errorf("read process RLIMIT_NOFILE: %w", err)
	}
	return limit.Cur, nil
}

func startCPUProfile(path string) (func(), error) {
	if strings.TrimSpace(path) == "" {
		return func() {}, nil
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	if err := pprof.StartCPUProfile(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		pprof.StopCPUProfile()
		if err := file.Close(); err != nil {
			log.Printf("close CPU profile: %v", err)
		}
	}, nil
}

func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func getPositiveIntEnv(key string, defaultValue int) (int, error) {
	value := getEnvOrDefault(key, strconv.Itoa(defaultValue))
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", key, value)
	}
	return parsed, nil
}

func getPositiveInt64Env(key string, defaultValue int64) (int64, error) {
	value := getEnvOrDefault(key, strconv.FormatInt(defaultValue, 10))
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 1 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", key, value)
	}
	return parsed, nil
}

func getFileModeEnv(key, defaultValue string) (os.FileMode, error) {
	value := getEnvOrDefault(key, defaultValue)
	parsed, err := strconv.ParseUint(value, 8, 12)
	if err != nil || parsed > 0o777 {
		return 0, fmt.Errorf("%s must be an octal permission mask from 000 to 777, got %q", key, value)
	}
	return os.FileMode(parsed), nil
}

func initLogger() (*zap.SugaredLogger, error) {
	logPath := getEnvOrDefault("LOG_PATH", "./logs/sftp.log")
	logLevel := getEnvOrDefault("LOG_LEVEL", "info")
	// Create the log parent when the configured path includes one. A bare
	// filename is valid and should not be mistaken for a directory.
	if logDir := filepath.Dir(logPath); logDir != "." {
		if err := os.MkdirAll(logDir, 0755); err != nil {
			return nil, fmt.Errorf("create log directory %q: %w", logDir, err)
		}
	}
	rotator := &lumberjack.Logger{
		Filename:   logPath,
		MaxSize:    20, // megabytes
		MaxBackups: 7,
		MaxAge:     14, // days
		Compress:   true,
	}
	file := zapcore.AddSync(rotator)
	console := zapcore.AddSync(os.Stdout)

	fileEncoderCfg := zap.NewProductionEncoderConfig()
	fileEncoderCfg.TimeKey = "ts"
	fileEncoderCfg.EncodeTime = zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05.000")
	fileEncoderCfg.EncodeLevel = zapcore.CapitalLevelEncoder
	consoleEncoderCfg := fileEncoderCfg
	consoleEncoderCfg.EncodeLevel = zapcore.CapitalColorLevelEncoder

	var debugLevel zapcore.Level
	if strings.ToLower(logLevel) == "debug" {
		debugLevel = zapcore.DebugLevel
	} else {
		debugLevel = zapcore.InfoLevel
	}
	fileCore := zapcore.NewCore(
		zapcore.NewJSONEncoder(fileEncoderCfg),
		file,
		debugLevel,
	)
	consoleCore := zapcore.NewCore(
		zapcore.NewConsoleEncoder(consoleEncoderCfg),
		console,
		debugLevel,
	)
	core := zapcore.NewTee(fileCore, consoleCore)
	logger := zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1)).Sugar()
	return logger, nil
}

func main() {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		log.Fatalf("Error loading .env file: %v", err)
	}
	if len(os.Args) > 1 && os.Args[1] != "tui" && os.Args[1] != "mount-couchbase-fuse" && os.Args[1] != "mount-fuse" {
		os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == "tui" {
		client := admincontrol.NewClient(getEnvOrDefault("ADMIN_SOCKET_PATH", "./data/admin.sock"))
		if err := adminui.Run(client); err != nil {
			log.Fatalf("Administrative TUI failed: %v", err)
		}
		return
	}
	if len(os.Args) == 4 && (os.Args[1] == "mount-fuse" || os.Args[1] == "mount-couchbase-fuse") {
		if err := runFuseCommand(os.Args[2], os.Args[3]); err != nil {
			log.Fatalf("FUSE mount failed: %v", err)
		}
		return
	}
	logger, err := initLogger()
	if err != nil {
		panic(err)
	}
	var (
		listenAddr  = getEnvOrDefault("LISTEN_ADDR", "0.0.0.0:2022")
		hostKeyPath = getEnvOrDefault("HOST_KEY_PATH", "./data/host_key")
	)
	// Create the host-key parent directory without treating a bare filename
	// as a directory of its own.
	if hostKeyDir := filepath.Dir(hostKeyPath); hostKeyDir != "." {
		if err := os.MkdirAll(hostKeyDir, 0755); err != nil {
			logger.Fatalf("Failed to create host-key directory: %v", err)
		}
	}
	// Ensure base users root exists (where user root dirs will be created)

	logger.Infof("Starting SFTP server on %s", listenAddr)
	// Couchbase Lite stores account/authentication records. CompactFS stores
	// all filesystem data, with one shared engine per account.
	accountDir := getEnvOrDefault("STORAGE_DB_DIR", "./data/storage")
	accountEngine, err := couchbasestorage.Open(accountDir, getEnvOrDefault("STORAGE_DB_NAME", "v-sftp"))
	if err != nil { logger.Fatalf("Failed to open account database: %v", err) }
	defer func() {
		if err := accountEngine.Close(); err != nil {
			logger.Errorf("Couchbase Lite shutdown failed: %v", err)
		}
	}()
	store := NewUserStore(accountEngine, logger)
	if store == nil { logger.Fatal("Failed to initialise account store.") }

	maxOpenVolumes, err := getPositiveIntEnv("FILESYSTEM_MAX_OPEN_VOLUMES", 32)
	if err != nil { logger.Fatalf("Invalid filesystem capacity configuration: %v", err) }
	fileLimit, err := processOpenFileSoftLimit()
	if err != nil { logger.Fatalf("Cannot determine open-file capacity: %v", err) }
	if err := validateProcessFileLimit(maxOpenVolumes, fileLimit); err != nil {
		logger.Fatalf("Insufficient open-file capacity: %v", err)
	}
	requiredFDs, _ := requiredProcessFileLimit(maxOpenVolumes)
	logger.Infof("Open-file budget validated: soft_limit=%d required=%d account_volumes=%d", fileLimit, requiredFDs, maxOpenVolumes)
	rawCacheBytes, err := getPositiveInt64Env("FILESYSTEM_RAW_CACHE_BYTES", 4 << 20)
	if err != nil { logger.Fatalf("Invalid filesystem cache configuration: %v", err) }
	filesystemManager, err := compactstorage.NewManager(compactstorage.ManagerConfig{
		BaseDir: getEnvOrDefault("FILESYSTEM_STORAGE_DIR", "./data/filesystems"),
		RawCacheBytes: rawCacheBytes,
		MaxOpenVolumes: maxOpenVolumes,
	})
	if err != nil { logger.Fatalf("Failed to initialise CompactFS: %v", err) }
	defer func() {
		if err := filesystemManager.Close(); err != nil {
			logger.Errorf("CompactFS shutdown failed: %v", err)
		}
	}()

	hostSigner, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		logger.Fatalf("Failed to load or create host key: %v", err)
	}
	authLimit, err := strconv.Atoi(getEnvOrDefault("AUTH_ATTEMPT_LIMIT", "10"))
	if err != nil || authLimit < 1 {
		logger.Fatalf("Invalid AUTH_ATTEMPT_LIMIT %q: expected a positive integer", getEnvOrDefault("AUTH_ATTEMPT_LIMIT", "10"))
	}
	authLimiter := newAuthAttemptLimiter(authLimit, time.Minute, 4096)
	maxSessionsPerAccount, err := getPositiveIntEnv("MAX_SESSIONS_PER_ACCOUNT", 8)
	if err != nil { logger.Fatalf("Invalid per-account session limit: %v", err) }
	accountSessions := newAccountSessionLimiter(maxSessionsPerAccount)
	// Validate the drain window before binding either listener.
	shutdownGracePeriod, err := configuredShutdownGracePeriod()
	if err != nil { logger.Fatalf("Invalid SFTP shutdown grace period: %v", err) }
	sftpUmask, err := getFileModeEnv("SFTP_UMASK", "022")
	if err != nil { logger.Fatalf("Invalid SFTP file-creation umask: %v", err) }
	metrics := newRuntimeMetrics()
	metrics.accountStorePath = accountDir
	metrics.filesystemStorePath = getEnvOrDefault("FILESYSTEM_STORAGE_DIR", "./data/filesystems")
	dummyPasswordHash, err := bcrypt.GenerateFromPassword([]byte("v-sftp-invalid-auth-placeholder"), bcrypt.DefaultCost)
	if err != nil { logger.Fatalf("Failed to initialise authentication verifier: %v", err) }
	sshConfig := &ssh.ServerConfig{
		NoClientAuth: false,
		PasswordCallback: passwordAuthCallback(store, logger, authLimiter, dummyPasswordHash, metrics),
		PublicKeyCallback: publicKeyAuthCallback(store, logger, authLimiter, metrics),
	}
	sshConfig.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		logger.Fatalf("Failed to listen on %s: %v", listenAddr, err)
	}
	logger.Infof("Listening on %s", listenAddr)

	healthAddr := getEnvOrDefault("HEALTH_ADDR", "127.0.0.1:8081")
	healthState, healthHandler := newHealthHandler(func(ctx context.Context) error {
		if accountEngine == nil { return errors.New("account database is not initialised") }
		return accountEngine.Ping()
	}, metrics)
	healthState.setReadinessCheck(func(ctx context.Context) error {
		if accountEngine == nil { return errors.New("account database is not initialised") }
		if err := accountEngine.Ping(); err != nil { return err }
		if filesystemManager == nil { return errors.New("CompactFS manager is not initialised") }
		return filesystemManager.Check(ctx)
	})
	healthListener, err := net.Listen("tcp", healthAddr)
	if err != nil {
		_ = listener.Close()
		logger.Fatalf("Failed to listen for health checks on %s: %v", healthAddr, err)
	}
	healthServer := &http.Server{
		Handler: healthHandler,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout: 3 * time.Second,
		WriteTimeout: 3 * time.Second,
		IdleTimeout: 30 * time.Second,
	}
	go func() {
		if err := healthServer.Serve(healthListener); err != nil && err != http.ErrServerClosed {
			logger.Errorf("Health endpoint server failed: %v", err)
		}
	}()
	healthState.ready.Store(true)
	logger.Infof("Health and metrics endpoints listening on %s (/livez, /readyz, /metrics)", healthAddr)

	// Stop accepting new sessions on SIGTERM/SIGINT, then close active
	// transports so SFTP handlers can release staged writers and resources.
	shutdownSignal := make(chan os.Signal, 1)
	signal.Notify(shutdownSignal, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(shutdownSignal)
	go func() {
		<-shutdownSignal
		healthState.ready.Store(false)
		_ = listener.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := healthServer.Shutdown(ctx); err != nil {
			logger.Errorf("Health endpoint shutdown failed: %v", err)
		}
	}()

	var activeMu sync.Mutex
	activeConnections := make(map[net.Conn]admincontrol.ConnectionSummary)
	adminSocketPath := getEnvOrDefault("ADMIN_SOCKET_PATH", "./data/admin.sock")
	adminServer, err := admincontrol.ListenWithManagement(adminSocketPath, func() admincontrol.Snapshot {
		activeMu.Lock()
		defer activeMu.Unlock()
		connections := make([]admincontrol.ConnectionSummary, 0, len(activeConnections))
		for _, connection := range activeConnections { connections = append(connections, connection) }
		return admincontrol.Snapshot{ActiveConnections: len(activeConnections), Connections: connections}
	}, getEnvOrDefault("LOG_PATH", "./logs/sftp.log"), store, func(actor admincontrol.Actor, operation, target string) {
		logger.Infof("AUDIT actor_uid=%d operation=%s target=%s", actor.UID, operation, target)
	})
	if err != nil {
		logger.Fatalf("Failed to start local administrative control socket: %v", err)
	}
	defer func() {
		if err := adminServer.Close(); err != nil {
			logger.Errorf("Administrative control shutdown failed: %v", err)
		}
	}()
	logger.Infof("Local administrative control socket listening at %s", adminSocketPath)
	var sessions sync.WaitGroup
	connectionSlots := make(chan struct{}, maxConcurrentSSHConnections)
	stopCPUProfile, profileErr := startCPUProfile(os.Getenv("SFTP_CPU_PROFILE_PATH"))
	if profileErr != nil {
		logger.Fatalf("Failed to start CPU profile: %v", profileErr)
	}
	defer stopCPUProfile()
	for {
		nConn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				break
			}
			logger.Errorf("Failed to accept incoming connection: %v", err)
			continue
		}
		select {
		case connectionSlots <- struct{}{}:
		default:
			logger.Warn("Connection limit reached; rejecting new connection")
			metrics.connectionsRejected.Add(1)
			_ = nConn.Close()
			continue
		}
		activeMu.Lock()
		activeConnections[nConn] = admincontrol.ConnectionSummary{RemoteAddr: nConn.RemoteAddr().String(), ConnectedAt: time.Now().UTC()}
		activeMu.Unlock()
		metrics.connectionsAccepted.Add(1)
		metrics.connectionsActive.Add(1)
		sessions.Add(1)
		go func(conn net.Conn) {
			defer sessions.Done()
			defer metrics.connectionsActive.Add(-1)
			defer conn.Close()
			defer func() {
				activeMu.Lock()
				delete(activeConnections, conn)
				activeMu.Unlock()
			}()
			defer func() { <-connectionSlots }()
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			sshConn, chans, reqs, err := ssh.NewServerConn(conn, sshConfig)
			if err != nil {
				logger.Errorf("SSH handshake failed (error type %T)", err)
				return
			}
			_ = conn.SetDeadline(time.Time{})
			username := sshConn.Permissions.Extensions["username"]
			if !accountSessions.Acquire(username) {
				metrics.connectionsRejected.Add(1)
				logger.Warn("Per-account authenticated session limit reached; rejecting connection")
				return
			}
			defer accountSessions.Release(username)
			activeMu.Lock()
			connection := activeConnections[conn]
			connection.Username = username
			activeConnections[conn] = connection
			activeMu.Unlock()
			logger.Infof("New SSH connection from %s (%s)", sshConn.RemoteAddr(), sshConn.ClientVersion())
			// Discard global requests
			go ssh.DiscardRequests(reqs)
			//handle channels
			for newChannel := range chans {
				if newChannel.ChannelType() != "session" {
					newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
					logger.Warnf("Unknown channel type: %s", newChannel.ChannelType())
					continue
				}
				channel, requests, err := newChannel.Accept()
				if err != nil {
					logger.Errorf("Could not accept SSH channel (error type %T)", err)
					continue
				}
				sessions.Add(1)
				go func(in <-chan *ssh.Request) {
					defer sessions.Done()
					for req := range in {
						if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
							// Handle SFTP subsystem request
							//Accept the request
							err := req.Reply(true, nil)
							if err != nil {
								logger.Errorf("Could not reply to SSH request (error type %T)", err)
								return
							}
							// Fetch user info from session
							username := sshConn.Permissions.Extensions["username"]
							cxt, cancel := context.WithTimeout(context.Background(), 5*time.Second)
							user, err := store.FetchUserByUsername(cxt, username)
							cancel()
							if err != nil { metrics.databaseErrors.Add(1) }
							if err != nil {
								logger.Errorf("Failed to load authenticated account (error type %T)", err)
								channel.Close()
								return
							}
							handler := &SftpHandler{user: user, logger: logger, umask: sftpUmask, umaskSet: true, metrics: metrics}
							filesystem, err := filesystemManager.ForUser(context.Background(), user.ID)
							if err != nil {
								metrics.storageErrors.Add(1)
								logger.Errorf("Failed to open authenticated account volume (error type %T)", err)
								channel.Close()
								return
							}
							handler.fs = filesystem
							handlers := sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler}
							server := sftp.NewRequestServer(&abortOnDisconnectConn{ReadWriteCloser: channel, handler: handler}, handlers, sftp.WithRSAllocator())
							if err := server.Serve(); err == io.EOF {
								server.Close()
								logger.Infof("SFTP client exited session.")
							} else if err != nil {
								logger.Errorf("SFTP server completed with error (error type %T)", err)
							}
							return
						} else {
							err := req.Reply(false, nil)
							if err != nil {
								logger.Errorf("Failed to reply to SSH client (error type %T)", err)
							}
							logger.Warnf("Unknown request type: %s", req.Type)
							continue
						}
					}
				}(requests)
			}
		}(nConn)
	}

	// Give existing clients a bounded drain window after readiness has
	// been withdrawn and new SSH accepts have stopped.
	drained := waitForSessionDrain(&sessions, shutdownGracePeriod, func() {
		logger.Warn("SFTP drain window expired; closing remaining transports")
		activeMu.Lock()
		defer activeMu.Unlock()
		for conn := range activeConnections {
			_ = conn.Close()
		}
	})
	if drained {
		logger.Info("All SFTP sessions drained cleanly")
	} else {
		// Do not close CompactFS or Couchbase Lite while a handler can still
		// hold a reader, writer, or account transaction. The helper waits for
		// actual goroutine exit after closing every SSH transport.
		logger.Info("All SFTP sessions stopped after forced transport close")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := healthServer.Shutdown(ctx); err != nil {
		logger.Errorf("Health endpoint shutdown failed: %v", err)
	}
	logger.Info("v-sftp shutdown complete")
}


// waitForSessionDrain waits for active SSH/SFTP handlers to finish. If the
// grace period expires, closeRemaining must interrupt their transports; the
// function still waits for every handler to exit before storage is closed.
// It returns true only when the sessions drained without forced closure.

// configuredShutdownGracePeriod validates the daemon's bounded drain window.
// It is called before either network listener is opened.
func configuredShutdownGracePeriod() (time.Duration, error) {
	seconds, err := getPositiveIntEnv("SFTP_SHUTDOWN_GRACE_SECONDS", 20)
	if err != nil { return 0, err }
	if seconds > 30 {
		return 0, fmt.Errorf("SFTP_SHUTDOWN_GRACE_SECONDS maximum is 30 seconds to remain within the 45-second supervisor grace period")
	}
	return time.Duration(seconds) * time.Second, nil
}

func waitForSessionDrain(sessions *sync.WaitGroup, gracePeriod time.Duration, closeRemaining func()) bool {
	done := make(chan struct{})
	go func() {
		sessions.Wait()
		close(done)
	}()
	timer := time.NewTimer(gracePeriod)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		closeRemaining()
		<-done
		return false
	}
}

// runFuseCommand owns the account engine and CompactFS manager for the entire
// mount lifetime. Returning errors (rather than calling log.Fatal here) lets
// deferred shutdown release both storage layers before main exits.
func runFuseCommand(mountpoint, accountID string) error {
	accountDir := getEnvOrDefault("STORAGE_DB_DIR", "./data/storage")
	engine, err := couchbasestorage.Open(accountDir, getEnvOrDefault("STORAGE_DB_NAME", "v-sftp"))
	if err != nil {
		return fmt.Errorf("open Couchbase Lite account store: %w", err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			log.Printf("Couchbase Lite shutdown failed: %v", err)
		}
	}()

	store := NewUserStore(engine, nil)
	if store == nil {
		return errors.New("Couchbase Lite account store is unavailable")
	}
	maxOpenVolumes, err := getPositiveIntEnv("FILESYSTEM_MAX_OPEN_VOLUMES", 32)
	if err != nil {
		return fmt.Errorf("invalid filesystem capacity configuration: %w", err)
	}
	rawCacheBytes, err := getPositiveInt64Env("FILESYSTEM_RAW_CACHE_BYTES", 4<<20)
	if err != nil {
		return fmt.Errorf("invalid filesystem cache configuration: %w", err)
	}
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{
		BaseDir: getEnvOrDefault("FILESYSTEM_STORAGE_DIR", "./data/filesystems"),
		RawCacheBytes: rawCacheBytes,
		MaxOpenVolumes: maxOpenVolumes,
	})
	if err != nil {
		return fmt.Errorf("open CompactFS manager: %w", err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			log.Printf("CompactFS shutdown failed: %v", err)
		}
	}()
	return runCompactFSFuse(store, manager, mountpoint, accountID)
}

// loadOrCreateHostKey loads an existing persistent SSH host key or creates one
// without following symlinks or overwriting a key created by another process.
