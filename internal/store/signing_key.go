package store

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"time"

	"gorm.io/gorm"
)

// SigningKey is the private key that signs the OIDC ID tokens of jobs, encrypted with the secret key.
type SigningKey struct {
	ID        int64
	Encrypted []byte `gorm:"not null"`
	CreatedAt time.Time
}

// SigningKey returns the key that signs ID tokens, creating it on first use. Clouds that trust gciwog
// keep its public half, so it is never replaced on its own. It needs the secret key.
func (s *Store) SigningKey() (*rsa.PrivateKey, error) {
	if len(s.secretKey) == 0 {
		return nil, ErrNoSecretKey
	}
	var row SigningKey
	err := s.db.Order("id").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		enc, err := encrypt(s.secretKey, string(der))
		if err != nil {
			return nil, err
		}
		return key, s.db.Create(&SigningKey{Encrypted: enc}).Error
	}
	if err != nil {
		return nil, err
	}
	der, err := decrypt(s.secretKey, row.Encrypted)
	if err != nil {
		return nil, errors.New("the ID token signing key does not decrypt with this secret_key")
	}
	key, err := x509.ParsePKCS8PrivateKey([]byte(der))
	if err != nil {
		return nil, err
	}
	rk, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the ID token signing key is not RSA")
	}
	return rk, nil
}
