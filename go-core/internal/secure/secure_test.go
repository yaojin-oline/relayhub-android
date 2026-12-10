package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"
)

func TestKeyringRoundTrip(t *testing.T) {
	dir := t.TempDir()
	kr, err := LoadKeyring(dir + "/secret.key")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := kr.Encrypt("hello-世界-123")
	if err != nil {
		t.Fatal(err)
	}
	if enc == "" || !strings.HasPrefix(enc, "v1:") {
		t.Fatalf("unexpected ciphertext: %q", enc)
	}
	dec, err := kr.Decrypt(enc)
	if err != nil {
		t.Fatal(err)
	}
	if dec != "hello-世界-123" {
		t.Fatalf("round trip mismatch: %q", dec)
	}
}

func TestGeneratePassword(t *testing.T) {
	for i := 0; i < 200; i++ {
		pwd, err := GeneratePassword(20)
		if err != nil {
			t.Fatal(err)
		}
		if len(pwd) != 20 {
			t.Fatalf("bad length %d", len(pwd))
		}
		var lower, upper, digit, symbol bool
		for _, r := range pwd {
			switch {
			case r >= 'a' && r <= 'z':
				lower = true
			case r >= 'A' && r <= 'Z':
				upper = true
			case r >= '0' && r <= '9':
				digit = true
			case strings.ContainsRune("!@#$%^&*-_=+", r):
				symbol = true
			}
		}
		if !lower || !upper || !digit || !symbol {
			t.Fatalf("password lacks a character class: %q", pwd)
		}
	}
}

func TestNewAPIEnvelopeRoundTrip(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	kid := "kid-test"
	enc, err := EncryptNewAPIPasswordV2(pubPEM, "p@ssw0rd-长密码", kid)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(enc, ".")
	if len(parts) != 4 || parts[0] != "v2" {
		t.Fatalf("bad v2 envelope: %q", enc)
	}
	wrapped, _ := base64.StdEncoding.DecodeString(parts[1])
	nonce, _ := base64.StdEncoding.DecodeString(parts[2])
	ct, _ := base64.StdEncoding.DecodeString(parts[3])
	keyBytes, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, key, wrapped, []byte("password-v2"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(keyBytes)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, []byte("password-v2:"+kid))
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "p@ssw0rd-长密码" {
		t.Fatalf("decrypted mismatch: %q", plain)
	}
}
