package main

import (
	"context"
	"errors"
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

	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)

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

func initLogger() (*zap.SugaredLogger, error) {
	logPath := getEnvOrDefault("LOG_PATH", "./logs/sftp.log")
	logLevel := getEnvOrDefault("LOG_LEVEL", "info")
	//Create log directory if not exists
	if err := os.MkdirAll(strings.TrimSuffix(logPath, "/"+filepath.Base(logPath)), 0755); err != nil {
		return nil, err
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

	encoderCfg := zap.NewProductionEncoderConfig()
	encoderCfg.TimeKey = "ts"
	encoderCfg.EncodeTime = zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05.000")
	encoderCfg.EncodeLevel = zapcore.CapitalColorLevelEncoder

	var debugLevel zapcore.Level
	if strings.ToLower(logLevel) == "debug" {
		debugLevel = zapcore.DebugLevel
	} else {
		debugLevel = zapcore.InfoLevel
	}
	fileCore := zapcore.NewCore(
		zapcore.NewConsoleEncoder(encoderCfg),
		file,
		debugLevel,
	)
	consoleCore := zapcore.NewCore(
		zapcore.NewConsoleEncoder(encoderCfg),
		console,
		zapcore.DebugLevel,
	)
	core := zapcore.NewTee(fileCore, consoleCore)
	logger := zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1)).Sugar()
	return logger, nil
}

func main() {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		log.Fatalf("Error loading .env file: %v", err)
	}
	if len(os.Args) > 1 && os.Args[1] != "tui" && os.Args[1] != "mount-db-fuse" && os.Args[1] != "mount-couchbase-fuse" {
		os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == "tui" {
		client := admincontrol.NewClient(getEnvOrDefault("ADMIN_SOCKET_PATH", "./data/admin.sock"))
		if err := adminui.Run(client); err != nil {
			log.Fatalf("Administrative TUI failed: %v", err)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "mount-db-fuse" {
		store := NewUserStore(getEnvOrDefault("DB_DSN", "./data/sftp.db"))
		defer store.db.Close()
		if err := runDatabaseFuse(store, os.Args[2], os.Args[3]); err != nil {
			log.Fatalf("FUSE mount failed: %v", err)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "mount-couchbase-fuse" {
		store := NewUserStore(getEnvOrDefault("DB_DSN", "./data/sftp.db"))
		defer store.db.Close()
		engine, err := couchbasestorage.Open(getEnvOrDefault("STORAGE_DB_DIR", "./data/storage"), getEnvOrDefault("STORAGE_DB_NAME", "v-sftp"))
		if err != nil { log.Fatalf("Couchbase Lite open failed: %v", err) }
		defer engine.Close()
		if err := migrateLegacySQLFilesystem(context.Background(), store, engine, store.logger); err != nil { log.Fatalf("Legacy SQL filesystem migration failed: %v", err) }
		if err := runCouchbaseFuse(store, engine, os.Args[2], os.Args[3]); err != nil { log.Fatalf("FUSE mount failed: %v", err) }
		return
	}
	logger, err := initLogger()
	if err != nil {
		panic(err)
	}
	var (
		dsn         = getEnvOrDefault("DB_DSN", "./data/sftp.db")
		listenAddr  = getEnvOrDefault("LISTEN_ADDR", "0.0.0.0:2022")
		hostKeyPath = getEnvOrDefault("HOST_KEY_PATH", "./data/host_key")
	)
	//create data directory if not exists
	if err := os.MkdirAll(strings.TrimSuffix(hostKeyPath, "/"+filepath.Base(hostKeyPath)), 0755); err != nil {
		logger.Fatalf("Failed to create data directory: %v", err)
	}
	// Ensure base users root exists (where user root dirs will be created)
	storageBackend := strings.ToLower(getEnvOrDefault("STORAGE_BACKEND", "couchbase"))
	if storageBackend != "filesystem" && storageBackend != "database" && storageBackend != "couchbase" { logger.Fatalf("Invalid STORAGE_BACKEND %q: expected filesystem, database (legacy), or couchbase", storageBackend) }
	storageRoot := ""
	if storageBackend == "filesystem" {
		storageRoot = getEnvOrDefault("BASE_FS_ROOT", "./data/fs")
		if err := os.MkdirAll(storageRoot, 0755); err != nil { logger.Fatalf("Failed to create USERS_ROOT (%s): %v", storageRoot, err) }
		info, err := os.Stat(storageRoot)
		if err != nil { logger.Fatalf("Failed to inspect USERS_ROOT (%s): %v", storageRoot, err) }
		if !info.IsDir() { logger.Fatalf("USERS_ROOT (%s) is not a directory", storageRoot) }
	}

	logger.Infof("Starting SFTP server on %s", listenAddr)
	store := NewUserStore(dsn)
	if store == nil {
		logger.Fatal("Failed to connect to the user store.")
	}
	defer store.db.Close()

	var storageEngine *couchbasestorage.Engine
	if storageBackend == "couchbase" {
		storageDir := getEnvOrDefault("STORAGE_DB_DIR", "./data/storage")
		storageEngine, err = couchbasestorage.Open(storageDir, getEnvOrDefault("STORAGE_DB_NAME", "v-sftp"))
		if err != nil { logger.Fatalf("Failed to open Couchbase Lite storage engine: %v", err) }
		defer storageEngine.Close()
		if err := migrateLegacySQLFilesystem(context.Background(), store, storageEngine, logger); err != nil {
			logger.Fatalf("Legacy SQL filesystem migration failed; Couchbase storage was not enabled: %v", err)
		}
	}

	hostSigner, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		logger.Fatalf("Failed to load or create host key: %v", err)
	}
	authLimit, err := strconv.Atoi(getEnvOrDefault("AUTH_ATTEMPT_LIMIT", "10"))
	if err != nil || authLimit < 1 {
		logger.Fatalf("Invalid AUTH_ATTEMPT_LIMIT %q: expected a positive integer", getEnvOrDefault("AUTH_ATTEMPT_LIMIT", "10"))
	}
	authLimiter := newAuthAttemptLimiter(authLimit, time.Minute, 4096)
	dummyPasswordHash, err := bcrypt.GenerateFromPassword([]byte("v-sftp-invalid-auth-placeholder"), bcrypt.DefaultCost)
	if err != nil { logger.Fatalf("Failed to initialise authentication verifier: %v", err) }
	sshConfig := &ssh.ServerConfig{
		NoClientAuth: false,
		PasswordCallback: passwordAuthCallback(store, logger, authLimiter, dummyPasswordHash),
		PublicKeyCallback: publicKeyAuthCallback(store, logger, authLimiter),
	}
	sshConfig.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		logger.Fatalf("Failed to listen on %s: %v", listenAddr, err)
	}
	logger.Infof("Listening on %s", listenAddr)

	healthAddr := getEnvOrDefault("HEALTH_ADDR", "127.0.0.1:8081")
	healthState, healthHandler := newHealthHandler(store.db)
	healthState.setReadinessCheck(func(ctx context.Context) error {
		if err := store.db.PingContext(ctx); err != nil { return err }
		if storageBackend == "filesystem" {
			info, err := os.Stat(storageRoot)
			if err != nil { return err }
			if !info.IsDir() { return os.ErrInvalid }
		}
		if storageBackend == "couchbase" { if storageEngine == nil { return errors.New("Couchbase storage engine is not initialised") }; if err := storageEngine.Ping(); err != nil { return err } }
		return nil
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
	logger.Infof("Health endpoints listening on %s (/livez, /readyz)", healthAddr)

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
		_ = healthServer.Shutdown(ctx)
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
	defer adminServer.Close()
	logger.Infof("Local administrative control socket listening at %s", adminSocketPath)
	var sessions sync.WaitGroup
	connectionSlots := make(chan struct{}, 256)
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
			_ = nConn.Close()
			continue
		}
		activeMu.Lock()
		activeConnections[nConn] = admincontrol.ConnectionSummary{RemoteAddr: nConn.RemoteAddr().String(), ConnectedAt: time.Now().UTC()}
		activeMu.Unlock()
		sessions.Add(1)
		go func(conn net.Conn) {
			defer sessions.Done()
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
				logger.Errorf("Failed to handshake: %v", err)
				return
			}
			_ = conn.SetDeadline(time.Time{})
			activeMu.Lock()
			connection := activeConnections[conn]
			connection.Username = sshConn.Permissions.Extensions["username"]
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
					logger.Errorf("Could not accept channel: %v", err)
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
								logger.Errorf("Could not reply to request: %v", err)
								return
							}
							// Fetch user info from session
							username := sshConn.Permissions.Extensions["username"]
							cxt, cancel := context.WithTimeout(context.Background(), 5*time.Second)
							user, err := store.FetchUserByUsername(cxt, username)
							cancel()
							if err != nil {
								logger.Errorf("Failed to fetch user %s: %v", username, err)
								channel.Close()
								return
							}
							handler := &SftpHandler{user: user, logger: logger, storageBackend: storageBackend}
							if storageBackend == "couchbase" {
								handler.fs = storageEngine.ForUser(user.ID)
								if err := handler.fs.EnsureRoot(context.Background()); err != nil { logger.Errorf("Failed to initialise Couchbase virtual root for %s: %v", username, err); channel.Close(); return }
							} else if storageBackend == "database" {
								handler.dbFS = &databaseFileSystem{db: store.db, dbType: store.dbType, userID: user.ID}
								defer handler.dbFS.close()
								if err := handler.dbFS.ensureRoot(); err != nil { logger.Errorf("Failed to initialise legacy SQL virtual root for %s: %v", username, err); channel.Close(); return }
							} else {
								handler.root, err = openUserFilesystemRoot(user)
								if err != nil { logger.Errorf("Failed to open confined filesystem root for %s: %v", username, err); channel.Close(); return }
								defer handler.root.Close()
							}
							handlers := sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler}
							server := sftp.NewRequestServer(channel, handlers)
							if err := server.Serve(); err == io.EOF {
								server.Close()
								logger.Infof("SFTP client exited session.")
							} else if err != nil {
								logger.Errorf("SFTP server completed with error: %v", err)
							}
							return
						} else {
							err := req.Reply(false, nil)
							if err != nil {
								logger.Errorf("Failed to reply to client: %v", err)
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
	done := make(chan struct{})
	go func() {
		sessions.Wait()
		close(done)
	}()
	select {
	case <-done:
		logger.Info("All SFTP sessions drained cleanly")
	case <-time.After(20 * time.Second):
		logger.Warn("SFTP drain window expired; closing remaining transports")
		activeMu.Lock()
		for conn := range activeConnections {
			_ = conn.Close()
		}
		activeMu.Unlock()
		select {
		case <-done:
			logger.Info("All SFTP sessions stopped after forced transport close")
		case <-time.After(3 * time.Second):
			logger.Warn("Timed out waiting for SFTP handlers after forced transport close")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = healthServer.Shutdown(ctx)
	logger.Info("v-sftp shutdown complete")
}

// loadOrCreateHostKey loads an existing persistent SSH host key or creates one
// without following symlinks or overwriting a key created by another process.
