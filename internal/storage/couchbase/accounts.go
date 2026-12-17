package couchbase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

var ErrAccountNotFound = errors.New("account not found")
var ErrAccountAlreadyExists = errors.New("account already exists")

var accountUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Account is an authentication and authorisation record stored in the same
// Couchbase Lite database as the virtual filesystem. Empty credential fields
// mean that the corresponding authentication method is not configured.
type Account struct {
	Type         string    `json:"type"`
	ID           int       `json:"id"`
	DisplayName  string    `json:"displayName"`
	GroupName    string    `json:"groupName"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"passwordHash,omitempty"`
	PublicKey    string    `json:"publicKey,omitempty"`
	Perms        uint8     `json:"perms"`
	Disabled     bool      `json:"disabled"`
	CreatedAt    time.Time `json:"createdAt"`
}

type accountSequence struct {
	Type       string `json:"type"`
	NextID     int    `json:"nextId"`
	AccountIDs []int  `json:"accountIds"`
}

type accountUsernameIndex struct {
	Type   string `json:"type"`
	UserID int    `json:"userId"`
}

// AccountStore shares the filesystem engine's primary database handle and
// transaction lock. Account records and filesystem documents therefore share
// one process ownership boundary and one atomic persistence domain.
type AccountStore struct {
	engine *Engine
}

func (e *Engine) Accounts() *AccountStore {
	return &AccountStore{engine: e}
}

func accountDocumentID(id int) string {
	return fmt.Sprintf("account::user::%d", id)
}

func accountUsernameDocumentID(username string) string {
	digest := sha256.Sum256([]byte(username))
	return "account::username::" + hex.EncodeToString(digest[:])
}

const accountSequenceDocumentID = "account::sequence"

func (s *AccountStore) valid() error {
	if s == nil || s.engine == nil {
		return errors.New("account store is not initialised")
	}
	return nil
}

func (s *AccountStore) readSequence() (accountSequence, error) {
	body, exists, err := s.engine.db.GetJSON(accountSequenceDocumentID)
	if err != nil {
		return accountSequence{}, err
	}
	if !exists {
		return accountSequence{Type: "account-sequence", AccountIDs: []int{}}, nil
	}
	var sequence accountSequence
	if err := json.Unmarshal(body, &sequence); err != nil {
		return accountSequence{}, fmt.Errorf("decode account sequence: %w", err)
	}
	if sequence.Type != "account-sequence" || sequence.NextID < 0 {
		return accountSequence{}, errors.New("account sequence document is invalid")
	}
	previousID := 0
	for _, id := range sequence.AccountIDs {
		if id <= previousID || id > sequence.NextID {
			return accountSequence{}, errors.New("account sequence ID index is invalid")
		}
		previousID = id
	}
	if sequence.NextID > 0 && len(sequence.AccountIDs) == 0 {
		return accountSequence{}, errors.New("account sequence is missing its account ID index")
	}
	return sequence, nil
}

func (s *AccountStore) getByID(id int) (*Account, bool, error) {
	body, exists, err := s.engine.db.GetJSON(accountDocumentID(id))
	if err != nil || !exists {
		return nil, exists, err
	}
	var account Account
	if err := json.Unmarshal(body, &account); err != nil {
		return nil, false, fmt.Errorf("decode account %d: %w", id, err)
	}
	if account.Type != "account" || account.ID != id {
		return nil, false, fmt.Errorf("account document %d contains mismatched ID %d", id, account.ID)
	}
	return &account, true, nil
}

func (s *AccountStore) GetByUsername(ctx context.Context, username string) (*Account, error) {
	if err := s.valid(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var account *Account
	err := s.engine.read(func() error {
		body, exists, err := s.engine.db.GetJSON(accountUsernameDocumentID(username))
		if err != nil {
			return err
		}
		if !exists {
			return ErrAccountNotFound
		}
		var index accountUsernameIndex
		if err := json.Unmarshal(body, &index); err != nil {
			return fmt.Errorf("decode account username index: %w", err)
		}
		if index.Type != "account-username" || index.UserID <= 0 {
			return errors.New("account username index is invalid")
		}
		var found bool
		account, found, err = s.getByID(index.UserID)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("account username index references missing account %d", index.UserID)
		}
		if account.Username != username {
			return errors.New("account username index does not match account record")
		}
		return nil
	})
	return account, err
}

func (s *AccountStore) List(ctx context.Context) ([]Account, error) {
	if err := s.valid(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accounts := make([]Account, 0)
	err := s.engine.read(func() error {
		sequence, err := s.readSequence()
		if err != nil {
			return err
		}
		for _, id := range sequence.AccountIDs {
			if err := ctx.Err(); err != nil {
				return err
			}
			account, exists, err := s.getByID(id)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("account ID index references missing account %d", id)
			}
			accounts = append(accounts, *account)
		}
		return nil
	})
	return accounts, err
}

func (s *AccountStore) Count(ctx context.Context) (int, error) {
	if err := s.valid(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	count := 0
	err := s.engine.read(func() error {
		sequence, err := s.readSequence()
		if err != nil {
			return err
		}
		count = len(sequence.AccountIDs)
		return nil
	})
	return count, err
}

func (s *AccountStore) SetDisabled(ctx context.Context, id int, disabled bool) error {
	if err := s.valid(); err != nil { return err }
	if err := ctx.Err(); err != nil { return err }
	if id <= 0 {
		return errors.New("account ID must be positive")
	}
	return s.engine.transact(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		account, exists, err := s.getByID(id)
		if err != nil {
			return err
		}
		if !exists {
			return ErrAccountNotFound
		}
		account.Disabled = disabled
		return s.putAccount(account)
	})
}

func (s *AccountStore) SetPermissions(ctx context.Context, id int, perms uint8) error {
	if err := s.valid(); err != nil { return err }
	if err := ctx.Err(); err != nil { return err }
	if id <= 0 {
		return errors.New("account ID must be positive")
	}
	if perms &^ uint8(0x0f) != 0 {
		return errors.New("permission bitmask contains unsupported flags")
	}
	return s.engine.transact(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		account, exists, err := s.getByID(id)
		if err != nil {
			return err
		}
		if !exists {
			return ErrAccountNotFound
		}
		account.Perms = perms
		return s.putAccount(account)
	})
}

func (s *AccountStore) CreatePublicKey(ctx context.Context, username, displayName, groupName, publicKey string, perms uint8) (int, error) {
	username, displayName, groupName = strings.TrimSpace(username), strings.TrimSpace(displayName), strings.TrimSpace(groupName)
	if err := validateAccountFields(username, displayName, groupName, perms); err != nil {
		return 0, err
	}
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(publicKey)))
	if err != nil || key == nil || len(options) != 0 || strings.TrimSpace(string(rest)) != "" {
		return 0, errors.New("provide exactly one valid OpenSSH public key without authorized_keys options")
	}
	account := Account{Username: username, DisplayName: displayName, GroupName: groupName, PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Perms: perms}
	return s.create(ctx, account)
}

func (s *AccountStore) CreatePassword(ctx context.Context, username, displayName, groupName, password string, perms uint8) (int, error) {
	username, displayName, groupName = strings.TrimSpace(username), strings.TrimSpace(displayName), strings.TrimSpace(groupName)
	if err := validateAccountFields(username, displayName, groupName, perms); err != nil {
		return 0, err
	}
	if len(password) < 12 || len(password) > 72 {
		return 0, errors.New("password must contain 12-72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, fmt.Errorf("hash account password: %w", err)
	}
	account := Account{Username: username, DisplayName: displayName, GroupName: groupName, PasswordHash: string(hash), Perms: perms}
	return s.create(ctx, account)
}

func validateAccountFields(username, displayName, groupName string, perms uint8) error {
	if !accountUsernamePattern.MatchString(username) || username == "." || username == ".." {
		return errors.New("username must be 1-64 safe filename characters")
	}
	if displayName == "" || groupName == "" {
		return errors.New("display name and group are required")
	}
	if perms == 0 || perms &^ uint8(0x0f) != 0 {
		return errors.New("permission bitmask must contain one or more supported permissions")
	}
	return nil
}

func (s *AccountStore) create(ctx context.Context, account Account) (int, error) {
	if err := s.valid(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var id int
	err := s.engine.transact(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, exists, err := s.engine.db.GetJSON(accountUsernameDocumentID(account.Username)); err != nil {
			return err
		} else if exists {
			return ErrAccountAlreadyExists
		}
		sequence, err := s.readSequence()
		if err != nil {
			return err
		}
		if sequence.NextID == int(^uint(0)>>1) {
			return errors.New("account ID sequence is exhausted")
		}
		id = sequence.NextID + 1
		account.ID = id
		account.Type = "account"
		account.CreatedAt = time.Now().UTC()
		if err := s.putAccount(&account); err != nil {
			return err
		}
		index, err := json.Marshal(accountUsernameIndex{Type: "account-username", UserID: id})
		if err != nil {
			return err
		}
		if err := s.engine.db.PutJSON(accountUsernameDocumentID(account.Username), index); err != nil {
			return err
		}
		sequence.NextID = id
		sequence.AccountIDs = append(sequence.AccountIDs, id)
		body, err := json.Marshal(sequence)
		if err != nil {
			return err
		}
		return s.engine.db.PutJSON(accountSequenceDocumentID, body)
	})
	return id, err
}

func (s *AccountStore) Import(ctx context.Context, account Account) error {
	if err := s.valid(); err != nil {
		return err
	}
	if account.ID <= 0 {
		return errors.New("imported account ID must be positive")
	}
	account.Type = "account"
	account.Username = strings.TrimSpace(account.Username)
	account.DisplayName = strings.TrimSpace(account.DisplayName)
	account.GroupName = strings.TrimSpace(account.GroupName)
	if !accountUsernamePattern.MatchString(account.Username) || account.Username == "." || account.Username == ".." {
		return fmt.Errorf("imported account %d has an invalid username", account.ID)
	}
	if account.DisplayName == "" || account.GroupName == "" {
		return fmt.Errorf("imported account %d has an empty display or group name", account.ID)
	}
	if account.Perms &^ uint8(0x0f) != 0 {
		return fmt.Errorf("imported account %d has invalid permissions", account.ID)
	}
	if account.CreatedAt.IsZero() {
		account.CreatedAt = time.Now().UTC()
	}
	return s.engine.transact(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		sequence, err := s.readSequence()
		if err != nil {
			return err
		}
		if existing, exists, err := s.getByID(account.ID); err != nil {
			return err
		} else if exists && !accountsEqual(*existing, account) {
			return fmt.Errorf("account ID %d already exists with different data", account.ID)
		}
		indexBody, indexExists, err := s.engine.db.GetJSON(accountUsernameDocumentID(account.Username))
		if err != nil {
			return err
		}
		if indexExists {
			var index accountUsernameIndex
			if err := json.Unmarshal(indexBody, &index); err != nil {
				return fmt.Errorf("decode account username index: %w", err)
			}
			if index.Type != "account-username" || index.UserID != account.ID {
				return fmt.Errorf("username %q already belongs to another account", account.Username)
			}
		}
		if _, exists, err := s.getByID(account.ID); err != nil {
			return err
		} else if !exists {
			if err := s.putAccount(&account); err != nil {
				return err
			}
		}
		if !indexExists {
			index, err := json.Marshal(accountUsernameIndex{Type: "account-username", UserID: account.ID})
			if err != nil {
				return err
			}
			if err := s.engine.db.PutJSON(accountUsernameDocumentID(account.Username), index); err != nil {
				return err
			}
		}
		if addAccountID(&sequence, account.ID) {
			return s.putSequence(sequence)
		}
		return nil
	})
}}

func (s *AccountStore) putAccount(account *Account) error {
	account.Type = "account"
	body, err := json.Marshal(account)
	if err != nil {
		return err
	}
	return s.engine.db.PutJSON(accountDocumentID(account.ID), body)
}

func addAccountID(sequence *accountSequence, id int) bool {
	index := sort.SearchInts(sequence.AccountIDs, id)
	if index < len(sequence.AccountIDs) && sequence.AccountIDs[index] == id {
		return false
	}
	sequence.AccountIDs = append(sequence.AccountIDs, 0)
	copy(sequence.AccountIDs[index+1:], sequence.AccountIDs[index:])
	sequence.AccountIDs[index] = id
	if id > sequence.NextID {
		sequence.NextID = id
	}
	return true
}

func (s *AccountStore) putSequence(sequence accountSequence) error {
	body, err := json.Marshal(sequence)
	if err != nil {
		return err
	}
	return s.engine.db.PutJSON(accountSequenceDocumentID, body)
}

func accountsEqual(a, b Account) bool {
	return a.Type == b.Type && a.ID == b.ID &&
		a.DisplayName == b.DisplayName &&
		a.GroupName == b.GroupName &&
		a.Username == b.Username &&
		a.PasswordHash == b.PasswordHash &&
		a.PublicKey == b.PublicKey &&
		a.Perms == b.Perms &&
		a.Disabled == b.Disabled &&
		a.CreatedAt.Equal(b.CreatedAt)
}
