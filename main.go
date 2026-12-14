package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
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
	sshConfig := &ssh.ServerConfig{
		NoClientAuth: false,
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			logger.Infof("Password auth attempt for user: %s", c.User())
			cxt, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			user, err := store.FetchUserByUsername(cxt, c.User())
			if err != nil {
				logger.Warnf("User %s not found: %v", c.User(), err)
				return nil, err
			}
			if user.Disabled {
				logger.Warnf("User %s is disabled", c.User())
				return nil, fmt.Errorf("user disabled")
			}
			if !user.PasswordHash.Valid {
				logger.Warnf("User %s has no password set", c.User())
				return nil, fmt.Errorf("no password set")
			}
			//use bcrypt to compare password
			if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash.String), pass); err != nil {
				logger.Warnf("Invalid password for user %s: %v", c.User(), err)
				return nil, fmt.Errorf("invalid password")
			}
			//attach user info to session
			perms := &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}
			return perms, nil
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			logger.Infof("Public key auth attempt for user: %s", c.User())
			cxt, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			user, err := store.FetchUserByUsername(cxt, c.User())
			if err != nil {
				logger.Warnf("User %s not found: %v", c.User(), err)
				return nil, err
			}
			if user.Disabled {
				logger.Warnf("User %s is disabled", c.User())
				return nil, fmt.Errorf("user disabled")
			}
			if !user.PublicKey.Valid {
				logger.Warnf("User %s has no public key set", c.User())
				return nil, fmt.Errorf("no public key set")
			}
			authorizedKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(user.PublicKey.String))
			if err != nil {
				logger.Warnf("Invalid public key for user %s: %v", c.User(), err)
				return nil, fmt.Errorf("invalid public key")
			}
			// compare marshaled keys to avoid depending on ssh.KeysEqual
			if !bytes.Equal(key.Marshal(), authorizedKey.Marshal()) {
				logger.Warnf("Public key mismatch for user %s", c.User())
				return nil, fmt.Errorf("public key mismatch")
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
	for {
		nConn, err := listener.Accept()
		if err != nil {
			logger.Errorf("Failed to accept incoming connection: %v", err)
			continue
		}
		go func(conn net.Conn) {
			defer conn.Close()
			sshConn, chans, reqs, err := ssh.NewServerConn(conn, sshConfig)
			if err != nil {
				logger.Errorf("Failed to handshake: %v", err)
				return
			}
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
func loadOrCreateHostKey(path string) (ssh.Signer, error) {
	if signer, err := loadHostKey(path); err == nil {
		return signer, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return nil, fmt.Errorf("generate SSH host key: %w", err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	encoded := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
	if len(encoded) == 0 {
		return nil, fmt.Errorf("encode SSH host key")
	}

	// O_EXCL makes first-run creation race-safe and refuses to follow a
	// pre-existing symlink or replace another process's newly-created key.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if os.IsExist(err) {
			return loadHostKey(path)
		}
		return nil, fmt.Errorf("create SSH host key: %w", err)
	}
	created := true
	defer func() {
		if created {
			_ = os.Remove(path)
		}
	}()
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("secure SSH host key permissions: %w", err)
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write SSH host key: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("sync SSH host key: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close SSH host key: %w", err)
	}
	created = false

	// Parse the exact PEM bytes written to disk, not the DER payload.
	signer, err := ssh.ParsePrivateKey(encoded)
	if err != nil {
		return nil, fmt.Errorf("parse generated SSH host key: %w", err)
	}
	return signer, nil
}

// loadHostKey rejects symlinks, non-regular files, and broadly-readable
// private keys before parsing the persisted PEM encoding.
func loadHostKey(path string) (ssh.Signer, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("SSH host key %q is not a regular file", path)
	}
	if runtime.GOOS != "windows" && before.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("SSH host key %q has insecure permissions %04o; require 0600 or stricter", path, before.Mode().Perm())
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, fmt.Errorf("SSH host key %q changed while opening; refusing unsafe path", path)
	}
	if after.Size() <= 0 || after.Size() > 1<<20 {
		return nil, fmt.Errorf("SSH host key %q has an invalid size", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("read SSH host key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("parse SSH host key %q: %w", path, err)
	}
	return signer, nil
}
