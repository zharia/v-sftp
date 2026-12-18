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

func passwordAuthCallback(store *UserStore, logger *zap.SugaredLogger, limiter *authAttemptLimiter, dummyHash []byte, metricSets ...*runtimeMetrics) func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
	var metrics *runtimeMetrics
	if len(metricSets) > 0 { metrics = metricSets[0] }
	recordFailure := func() { if metrics != nil { metrics.authenticationFailures.Add(1) } }
	return func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		now := time.Now()
		if !limiter.Allow(conn.RemoteAddr().String(), now) || !limiter.AllowAccount(conn.User(), now) { recordFailure(); return nil, errors.New("authentication failed") }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		user, lookupErr := store.FetchUserByUsername(ctx, conn.User())
		candidateHash := dummyHash
		eligible := lookupErr == nil && user != nil && !user.Disabled && user.PasswordHash != ""
		if eligible { candidateHash = []byte(user.PasswordHash) }
		// Always perform a bcrypt verification, including unknown, disabled,
		// and key-only accounts, to reduce username-enumeration timing leaks.
		passwordErr := bcrypt.CompareHashAndPassword(candidateHash, password)
		if !eligible || passwordErr != nil {
			if lookupErr != nil { logger.Warnf("Password authentication lookup failed: %v", lookupErr); if metrics != nil { metrics.databaseErrors.Add(1) } }
			logger.Warn("Password authentication rejected")
			recordFailure()
			return nil, errors.New("authentication failed")
		}
		if metrics != nil { metrics.authenticationSuccesses.Add(1) }
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}
}

func publicKeyAuthCallback(store *UserStore, logger *zap.SugaredLogger, limiter *authAttemptLimiter, metricSets ...*runtimeMetrics) func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
	var metrics *runtimeMetrics
	if len(metricSets) > 0 { metrics = metricSets[0] }
	recordFailure := func() { if metrics != nil { metrics.authenticationFailures.Add(1) } }
	return func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		now := time.Now()
		if !limiter.Allow(conn.RemoteAddr().String(), now) || !limiter.AllowAccount(conn.User(), now) { recordFailure(); return nil, errors.New("authentication failed") }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		user, err := store.FetchUserByUsername(ctx, conn.User())
		if err != nil || user == nil || user.Disabled || user.PublicKey == "" {
			if err != nil { logger.Warnf("Public-key authentication lookup failed: %v", err); if metrics != nil { metrics.databaseErrors.Add(1) } }
			recordFailure()
			return nil, errors.New("authentication failed")
		}
		authorizedKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(user.PublicKey))
		if err != nil {
			logger.Warnf("Stored public-key configuration is invalid: %v", err)
			recordFailure()
			return nil, errors.New("authentication failed")
		}
		if !bytes.Equal(key.Marshal(), authorizedKey.Marshal()) {
			logger.Warn("Public-key authentication rejected")
			recordFailure()
			return nil, errors.New("authentication failed")
		}
		if metrics != nil { metrics.authenticationSuccesses.Add(1) }
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}
}
