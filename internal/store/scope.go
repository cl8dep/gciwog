package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"gorm.io/gorm"
)

// ScopeVar is a plaintext CI variable scoped to a forge, org, or repo.
// Scope is determined by which fields are set:
//
//	Forge only       → applies to every repo on that forge
//	Forge + Org      → applies to every repo in that org
//	Forge + Org + Repo → applies only to that repo
//
// An empty Env matches all environments; a non-empty Env matches only jobs
// whose environment.name equals it.
type ScopeVar struct {
	ID    int64
	Forge string `gorm:"not null;index:idx_scope_var,unique"`
	Org   string `gorm:"not null;index:idx_scope_var,unique"`
	Repo  string `gorm:"not null;index:idx_scope_var,unique"`
	Env   string `gorm:"not null;index:idx_scope_var,unique"`
	Key   string `gorm:"not null;index:idx_scope_var,unique"`
	Value string
}

// ScopeSecret is an AES-256-GCM encrypted CI variable. It is always masked in runner logs.
// Value is populated by the store after decryption; it is never persisted.
type ScopeSecret struct {
	ID             int64
	Forge          string `gorm:"not null;index:idx_scope_secret,unique"`
	Org            string `gorm:"not null;index:idx_scope_secret,unique"`
	Repo           string `gorm:"not null;index:idx_scope_secret,unique"`
	Env            string `gorm:"not null;index:idx_scope_secret,unique"`
	Key            string `gorm:"not null;index:idx_scope_secret,unique"`
	EncryptedValue []byte
	Value          string `gorm:"-"` // populated after decrypt; never stored
}

func scopeOrder() string {
	return "(CASE WHEN repo != '' THEN 2 WHEN org != '' THEN 1 ELSE 0 END) ASC, (CASE WHEN env != '' THEN 1 ELSE 0 END) ASC"
}

func scopeWhere(forge, org, repo, env string) (string, []any) {
	return "forge = ? AND (org = '' OR org = ?) AND (repo = '' OR repo = ?) AND (env = '' OR env = ?)",
		[]any{forge, org, repo, env}
}

// ScopeVars returns variables that apply to the given scope ordered forge→org→repo
// so callers can merge with last-wins to respect specificity.
func (s *Store) ScopeVars(forge, org, repo, env string) ([]*ScopeVar, error) {
	var out []*ScopeVar
	cond, args := scopeWhere(forge, org, repo, env)
	err := s.db.Where(cond, args...).Order(scopeOrder()).Find(&out).Error
	return out, err
}

// ScopeSecrets returns secrets that apply to the given scope, decrypted.
// Returns nil when no secret_key is configured.
func (s *Store) ScopeSecrets(forge, org, repo, env string) ([]*ScopeSecret, error) {
	if len(s.secretKey) == 0 {
		return nil, nil
	}
	var rows []*ScopeSecret
	cond, args := scopeWhere(forge, org, repo, env)
	if err := s.db.Where(cond, args...).Order(scopeOrder()).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		v, err := decrypt(s.secretKey, r.EncryptedValue)
		if err != nil {
			return nil, fmt.Errorf("secret %d (%s): %w", r.ID, r.Key, err)
		}
		r.Value = v
	}
	return rows, nil
}

// — Vars CRUD —

func (s *Store) ListScopeVars(forge, org, repo string) ([]*ScopeVar, error) {
	var out []*ScopeVar
	err := s.db.Where("forge = ? AND org = ? AND repo = ?", forge, org, repo).Order("key").Find(&out).Error
	return out, err
}

func (s *Store) CreateScopeVar(v *ScopeVar) error { return s.db.Create(v).Error }

func (s *Store) UpdateScopeVar(id int64, key, value, env string) error {
	return s.db.Model(&ScopeVar{ID: id}).Updates(map[string]any{"key": key, "value": value, "env": env}).Error
}

func (s *Store) DeleteScopeVar(id int64) error {
	return s.db.Delete(&ScopeVar{}, id).Error
}

// ErrNoSecretKey means secrets cannot be stored because secret_key is not configured.
var ErrNoSecretKey = errors.New("secret_key is not configured")

// — Secrets CRUD —

func (s *Store) ListScopeSecrets(forge, org, repo string) ([]*ScopeSecret, error) {
	var out []*ScopeSecret
	// Value is never returned in list; EncryptedValue is kept server-side only.
	err := s.db.Select("id, forge, org, repo, env, key").
		Where("forge = ? AND org = ? AND repo = ?", forge, org, repo).
		Order("key").Find(&out).Error
	return out, err
}

func (s *Store) CreateScopeSecret(ss *ScopeSecret) error {
	if len(s.secretKey) == 0 {
		return ErrNoSecretKey
	}
	enc, err := encrypt(s.secretKey, ss.Value)
	if err != nil {
		return err
	}
	ss.EncryptedValue = enc
	ss.Value = ""
	return s.db.Create(ss).Error
}

func (s *Store) UpdateScopeSecret(id int64, key, value, env string) error {
	if len(s.secretKey) == 0 {
		return ErrNoSecretKey
	}
	fields := map[string]any{"key": key, "env": env}
	if value != "" {
		enc, err := encrypt(s.secretKey, value)
		if err != nil {
			return err
		}
		fields["encrypted_value"] = enc
	}
	return s.db.Model(&ScopeSecret{ID: id}).Updates(fields).Error
}

func (s *Store) DeleteScopeSecret(id int64) error {
	return s.db.Delete(&ScopeSecret{}, id).Error
}

// — AES-256-GCM —

func encrypt(key []byte, plaintext string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plaintext), nil), nil
}

func decrypt(key, data []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(data) < ns {
		return "", errors.New("ciphertext too short")
	}
	plain, err := gcm.Open(nil, data[:ns], data[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// GetScopeVar fetches a single var by id.
func (s *Store) GetScopeVar(id int64) (*ScopeVar, error) {
	var v ScopeVar
	if err := s.db.First(&v, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &v, nil
}

// GetScopeSecret fetches a single secret by id (no decryption).
func (s *Store) GetScopeSecret(id int64) (*ScopeSecret, error) {
	var ss ScopeSecret
	if err := s.db.Select("id, forge, org, repo, env, key").First(&ss, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &ss, nil
}

// CheckSecretKey verifies the configured key can decrypt every stored secret, so a
// missing or rotated key fails at startup instead of silently dropping secrets from jobs.
func (s *Store) CheckSecretKey() error {
	var rows []*ScopeSecret
	if err := s.db.Select("id, key, encrypted_value").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) > 0 && len(s.secretKey) == 0 {
		return fmt.Errorf("%d stored CI secrets need secret_key or secret_key_file to be set", len(rows))
	}
	for _, r := range rows {
		if _, err := decrypt(s.secretKey, r.EncryptedValue); err != nil {
			return fmt.Errorf("secret_key cannot decrypt stored secret %d (%s): wrong or rotated key", r.ID, r.Key)
		}
	}
	return nil
}
