package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/joho/godotenv"

	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)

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
	if len(os.Args) == 4 && os.Args[1] == "mount-db-fuse" {
		store := NewUserStore(getEnvOrDefault("DB_DSN", "./data/sftp.db"))
		defer store.db.Close()
		if err := runDatabaseFuse(store, os.Args[2], os.Args[3]); err != nil {
			log.Fatalf("FUSE mount failed: %v", err)
		}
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
	storageBackend := strings.ToLower(getEnvOrDefault("STORAGE_BACKEND", "filesystem"))
	if storageBackend != "filesystem" && storageBackend != "database" { logger.Fatalf("Invalid STORAGE_BACKEND %q: expected filesystem or database", storageBackend) }
	if storageBackend == "filesystem" {
		usersBase := getEnvOrDefault("BASE_FS_ROOT", "./data/fs")
		if err := os.MkdirAll(usersBase, 0755); err != nil { logger.Warnf("Failed to create USERS_ROOT (%s): %v", usersBase, err) }
	}

	logger.Infof("Starting SFTP server on %s", listenAddr)
	store := NewUserStore(dsn)
	if store == nil {
		logger.Fatal("Failed to connect to the user store.")
	}
	defer store.db.Close()

	hostSigner, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		logger.Fatalf("Failed to load or create host key: %v", err)
	}
	authLimiter := newAuthAttemptLimiter(10, time.Minute, 4096)
	dummyPasswordHash, err := bcrypt.GenerateFromPassword([]byte("v-sftp-invalid-auth-placeholder"), bcrypt.DefaultCost)
	if err != nil { logger.Fatalf("Failed to initialise authentication verifier: %v", err) }
	sshConfig := &ssh.ServerConfig{
		NoClientAuth: false,
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if !authLimiter.Allow(c.RemoteAddr().String(), time.Now()) { return nil, errors.New("authentication failed") }
			cxt, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			user, lookupErr := store.FetchUserByUsername(cxt, c.User())
			candidateHash := dummyPasswordHash
			eligible := lookupErr == nil && user != nil && !user.Disabled && user.PasswordHash.Valid
			if eligible { candidateHash = []byte(user.PasswordHash.String) }
			// Always perform a bcrypt verification, including unknown, disabled,
			// and key-only accounts, to reduce username-enumeration timing leaks.
			passwordErr := bcrypt.CompareHashAndPassword(candidateHash, pass)
			if !eligible || passwordErr != nil {
				if lookupErr != nil { logger.Warnf("Password authentication lookup failed: %v", lookupErr) }
				logger.Warn("Password authentication rejected")
				return nil, errors.New("authentication failed")
			}
			//attach user info to session
			perms := &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}
			return perms, nil
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !authLimiter.Allow(c.RemoteAddr().String(), time.Now()) { return nil, errors.New("authentication failed") }
			cxt, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			user, err := store.FetchUserByUsername(cxt, c.User())
			if err != nil {
				logger.Warnf("Public-key authentication lookup failed: %v", err)
				return nil, errors.New("authentication failed")
			}
			if user.Disabled {
				return nil, errors.New("authentication failed")
			}
			if !user.PublicKey.Valid {
				return nil, errors.New("authentication failed")
			}
			authorizedKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(user.PublicKey.String))
			if err != nil {
				logger.Warnf("Stored public-key configuration is invalid: %v", err)
				return nil, errors.New("authentication failed")
			}
			// compare marshaled keys to avoid depending on ssh.KeysEqual
			if !bytes.Equal(key.Marshal(), authorizedKey.Marshal()) {
				logger.Warnf("Public-key authentication rejected")
				return nil, errors.New("authentication failed")
			}
			//attach user info to session
			perms := &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}
			return perms, nil
		},
	}

	sshConfig.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		logger.Fatalf("Failed to listen on %s: %v", listenAddr, err)
	}
	logger.Infof("Listening on %s", listenAddr)
	connectionSlots := make(chan struct{}, 256)
	for {
		nConn, err := listener.Accept()
		if err != nil {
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
		go func(conn net.Conn) {
			defer conn.Close()
			defer func() { <-connectionSlots }()
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			sshConn, chans, reqs, err := ssh.NewServerConn(conn, sshConfig)
			if err != nil {
				logger.Errorf("Failed to handshake: %v", err)
				return
			}
			_ = conn.SetDeadline(time.Time{})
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
				go func(in <-chan *ssh.Request) {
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
							if storageBackend == "database" {
								handler.dbFS = &databaseFileSystem{db: store.db, dbType: store.dbType, userID: user.ID}
								defer handler.dbFS.close()
								if err := handler.dbFS.ensureRoot(); err != nil { logger.Errorf("Failed to initialise virtual root for %s: %v", username, err); channel.Close(); return }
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
}

// loadOrCreateHostKey loads an existing persistent SSH host key or creates one
// without following symlinks or overwriting a key created by another process.
