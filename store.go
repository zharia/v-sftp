package main

import (
	"context"
	"fmt"
	"sort"
	"time"

	"go.uber.org/zap"

	"codelabs.co.zm/v-sftp/internal/admin"
	"codelabs.co.zm/v-sftp/internal/admincontrol"
	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

type Permission uint8

const (
	PermRead   Permission = 1 << 0
	PermList   Permission = 1 << 1
	PermWrite  Permission = 1 << 2
	PermDelete Permission = 1 << 3
)

type User struct {
	ID           int
	DisplayName  string
	GroupName    string
	Username     string
	PasswordHash string
	PublicKey    string
	Perms        Permission
	Disabled     bool
	CreatedAt    time.Time
}

// UserStore is the daemon-facing account service. Account/authentication
// records remain in Couchbase Lite; SFTP filesystem metadata and payloads are
// owned independently by the CompactFS account-volume manager.
type UserStore struct {
	engine   *couchbasestorage.Engine
	accounts *couchbasestorage.AccountStore
	logger   *zap.SugaredLogger
}

func NewUserStore(engine *couchbasestorage.Engine, logger *zap.SugaredLogger) *UserStore {
	if engine == nil {
		return nil
	}
	return &UserStore{engine: engine, accounts: engine.Accounts(), logger: logger}
}

func (s *UserStore) FetchUserByUsername(ctx context.Context, username string) (*User, error) {
	if s == nil || s.accounts == nil {
		return nil, fmt.Errorf("account store is not initialised")
	}
	account, err := s.accounts.GetByUsername(ctx, username)
	if err != nil {
		return nil, err
	}
	return userFromAccount(account), nil
}

func (s *UserStore) InspectStorage(ctx context.Context) (admincontrol.StorageReport, error) {
	report := admincontrol.StorageReport{
		Backend: "compactfs",
		DatabaseDriver: "bbolt (CompactFS filesystem); couchbase-lite (accounts)",
		DatabaseStatus: "unreachable",
		FilesystemRootStatus: "account-volumes-opened-on-demand",
		IntegrityStatus: "not_checked",
	}
	if s == nil || s.accounts == nil || s.engine == nil {
		return report, fmt.Errorf("account storage is not initialised")
	}
	started := time.Now()
	if err := s.engine.Ping(); err != nil {
		return report, err
	}
	report.DatabaseLatencyMS = time.Since(started).Milliseconds()
	report.DatabaseStatus = "connected"
	count, err := s.accounts.Count(ctx)
	if err != nil {
		return report, err
	}
	report.UserCount = int64(count)
	report.IntegrityStatus = "account-store-connected"
	return report, nil
}

// ListUsers returns a credential-free account inventory for administrative
// displays. Password hashes and public keys never leave the daemon boundary.
func (s *UserStore) ListUsers(ctx context.Context) ([]admin.UserSummary, error) {
	if s == nil || s.accounts == nil {
		return nil, fmt.Errorf("account store is not initialised")
	}
	accounts, err := s.accounts.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	users := make([]admin.UserSummary, 0, len(accounts))
	for _, account := range accounts {
		authMethod := "unknown"
		switch {
		case account.PasswordHash != "" && account.PublicKey != "":
			authMethod = "password + public key"
		case account.PasswordHash != "":
			authMethod = "password"
		case account.PublicKey != "":
			authMethod = "public key"
		}
		users = append(users, admin.UserSummary{
			ID: account.ID,
			Username: account.Username,
			DisplayName: account.DisplayName,
			GroupName: account.GroupName,
			Perms: account.Perms,
			Disabled: account.Disabled,
			AuthMethod: authMethod,
			CreatedAt: account.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Username < users[j].Username })
	return users, nil
}

func (s *UserStore) SetUserDisabled(ctx context.Context, userID int, disabled bool) error {
	if s == nil || s.accounts == nil {
		return fmt.Errorf("account store is not initialised")
	}
	if err := s.accounts.SetDisabled(ctx, userID, disabled); err != nil {
		return err
	}
	if s.logger != nil {
		s.logger.Infof("Administrative account status changed: user_id=%d disabled=%t", userID, disabled)
	}
	return nil
}

func (s *UserStore) SetUserPermissions(ctx context.Context, userID int, perms uint8) error {
	if s == nil || s.accounts == nil {
		return fmt.Errorf("account store is not initialised")
	}
	if err := s.accounts.SetPermissions(ctx, userID, perms); err != nil {
		return err
	}
	if s.logger != nil {
		s.logger.Infof("Administrative account permissions changed: user_id=%d perms=%d", userID, perms)
	}
	return nil
}

func (s *UserStore) CreatePublicKeyUser(ctx context.Context, username, displayName, groupName, publicKey string, perms uint8) (int, error) {
	if s == nil || s.accounts == nil {
		return 0, fmt.Errorf("account store is not initialised")
	}
	id, err := s.accounts.CreatePublicKey(ctx, username, displayName, groupName, publicKey, perms)
	if err != nil {
		return 0, err
	}
	if s.logger != nil {
		s.logger.Infof("Administrative public-key account created: user_id=%d username=%s perms=%d", id, username, perms)
	}
	return id, nil
}

func (s *UserStore) CreatePasswordUser(ctx context.Context, username, displayName, groupName, password string, perms uint8) (int, error) {
	if s == nil || s.accounts == nil {
		return 0, fmt.Errorf("account store is not initialised")
	}
	id, err := s.accounts.CreatePassword(ctx, username, displayName, groupName, password, perms)
	if err != nil {
		return 0, err
	}
	if s.logger != nil {
		s.logger.Infof("Administrative password account created: user_id=%d username=%s perms=%d", id, username, perms)
	}
	return id, nil
}

func (s *UserStore) ImportAccount(ctx context.Context, user User) error {
	if s == nil || s.accounts == nil {
		return fmt.Errorf("account store is not initialised")
	}
	return s.accounts.Import(ctx, couchbasestorage.Account{
		ID: user.ID,
		DisplayName: user.DisplayName,
		GroupName: user.GroupName,
		Username: user.Username,
		PasswordHash: user.PasswordHash,
		PublicKey: user.PublicKey,
		Perms: uint8(user.Perms),
		Disabled: user.Disabled,
		CreatedAt: user.CreatedAt,
	})
}

func userFromAccount(account *couchbasestorage.Account) *User {
	if account == nil {
		return nil
	}
	return &User{
		ID: account.ID,
		DisplayName: account.DisplayName,
		GroupName: account.GroupName,
		Username: account.Username,
		PasswordHash: account.PasswordHash,
		PublicKey: account.PublicKey,
		Perms: Permission(account.Perms),
		Disabled: account.Disabled,
		CreatedAt: account.CreatedAt,
	}
}
