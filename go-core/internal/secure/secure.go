package secure

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type Keyring struct {
	key []byte
}

func LoadKeyring(path string) (*Keyring, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	var key []byte
	if b, err := os.ReadFile(path); err == nil {
		key = b
	} else if os.IsNotExist(err) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}
	if len(key) < 32 {
		return nil, errors.New("secret key is too short")
	}
	return &Keyring{key: key[:32]}, nil
}

// Encrypt and Decrypt retain the existing string API for settings and adapters.
// Credential persistence uses the byte API; both use the same v1 wire format.
func (k *Keyring) Encrypt(plain string) (string, error) {
	b, err := k.EncryptBytes([]byte(plain))
	return string(b), err
}
func (k *Keyring) Decrypt(ciphertext string) (string, error) {
	b, err := k.DecryptBytes([]byte(ciphertext))
	return string(b), err
}

func (k *Keyring) EncryptBytes(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return []byte{}, nil
	}
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plain, nil)
	raw := append(nonce, sealed...)
	return []byte("v1:" + base64.RawStdEncoding.EncodeToString(raw)), nil
}

func (k *Keyring) DecryptBytes(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return []byte{}, nil
	}
	if !bytes.HasPrefix(ciphertext, []byte("v1:")) {
		return nil, errors.New("unsupported ciphertext")
	}
	raw, err := base64.RawStdEncoding.DecodeString(string(bytes.TrimPrefix(ciphertext, []byte("v1:"))))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return nil, err
	}
	return plain, nil
}

func ParseRSAPublicKey(pemText string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("invalid public key PEM")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		if cert, certErr := x509.ParseCertificate(block.Bytes); certErr == nil {
			pub = cert.PublicKey
		} else {
			return nil, err
		}
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("public key is not RSA")
	}
	return rsaPub, nil
}

// EncryptNewAPIPasswordV2 mirrors new-api's v2 envelope:
// v2.<wrapped-key>.<nonce>.<AES-GCM ciphertext>, AAD = "password-v2:<kid>".
func EncryptNewAPIPasswordV2(pemText, password, kid string) (string, error) {
	pub, err := ParseRSAPublicKey(pemText)
	if err != nil {
		return "", err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, key, []byte("password-v2"))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(password), []byte("password-v2:"+kid))
	return fmt.Sprintf("v2.%s.%s.%s",
		base64.StdEncoding.EncodeToString(wrapped),
		base64.StdEncoding.EncodeToString(nonce),
		base64.StdEncoding.EncodeToString(ciphertext),
	), nil
}

func EncryptNewAPIPasswordLegacy(pemText, password string) (string, error) {
	pub, err := ParseRSAPublicKey(pemText)
	if err != nil {
		return "", err
	}
	ct, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, []byte(password), nil)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ct), nil
}

func GeneratePassword(length int) (string, error) {
	if length < 12 {
		length = 20
	}
	const lower = "abcdefghijkmnopqrstuvwxyz"
	const upper = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	const digits = "23456789"
	const symbols = "!@#$%^&*-_=+"
	all := lower + upper + digits + symbols
	out := make([]byte, length)
	pick := func(set string) (byte, error) {
		b := make([]byte, 1)
		if _, err := rand.Read(b); err != nil {
			return 0, err
		}
		return set[int(b[0])%len(set)], nil
	}
	var err error
	if out[0], err = pick(lower); err != nil {
		return "", err
	}
	if out[1], err = pick(upper); err != nil {
		return "", err
	}
	if out[2], err = pick(digits); err != nil {
		return "", err
	}
	if out[3], err = pick(symbols); err != nil {
		return "", err
	}
	for i := 4; i < length; i++ {
		b := make([]byte, 1)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		out[i] = all[int(b[0])%len(all)]
	}
	// shuffle
	for i := len(out) - 1; i > 0; i-- {
		b := make([]byte, 1)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		j := int(b[0]) % (i + 1)
		out[i], out[j] = out[j], out[i]
	}
	return string(out), nil
}
