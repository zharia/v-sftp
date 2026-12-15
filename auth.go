package main

import (
	"bytes"
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
	"go.uber.org/zap"
)

func passwordAuthCallback(store *UserStore, logger *zap.SugaredLogger, limiter *authAttemptLimiter, dummyHash []byte) func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
	return func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		now := time.Now()
		if !limiter.Allow(conn.RemoteAddr().String(), now) || !limiter.AllowAccount(conn.User(), now) { return nil, errors.New("authentication failed") }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		user, lookupErr := store.FetchUserByUsername(ctx, conn.User())
		candidateHash := dummyHash
		eligible := lookupErr == nil && user != nil && !user.Disabled && user.PasswordHash.Valid
		if eligible { candidateHash = []byte(user.PasswordHash.String) }
		// Always perform a bcrypt verification, including unknown, disabled,
		// and key-only accounts, to reduce username-enumeration timing leaks.
		passwordErr := bcrypt.CompareHashAndPassword(candidateHash, password)
		if !eligible || passwordErr != nil {
			if lookupErr != nil { logger.Warnf("Password authentication lookup failed: %v", lookupErr) }
			logger.Warn("Password authentication rejected")
			return nil, errors.New("authentication failed")
		}
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}
}

func publicKeyAuthCallback(store *UserStore, logger *zap.SugaredLogger, limiter *authAttemptLimiter) func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
	return func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		now := time.Now()
		if !limiter.Allow(conn.RemoteAddr().String(), now) || !limiter.AllowAccount(conn.User(), now) { return nil, errors.New("authentication failed") }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		user, err := store.FetchUserByUsername(ctx, conn.User())
		if err != nil || user == nil || user.Disabled || !user.PublicKey.Valid {
			if err != nil { logger.Warnf("Public-key authentication lookup failed: %v", err) }
			return nil, errors.New("authentication failed")
		}
		authorizedKeys, err := parseStoredPublicKeys(user.PublicKey.String)
		if err != nil { logger.Warnf("Stored public-key configuration is invalid: %v", err); return nil, errors.New("authentication failed") }
		for _, authorizedKey := range authorizedKeys {
			if bytes.Equal(key.Marshal(), authorizedKey.Key.Marshal()) { return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil }
		}
		logger.Warn("Public-key authentication rejected")
		return nil, errors.New("authentication failed")
	}
}
