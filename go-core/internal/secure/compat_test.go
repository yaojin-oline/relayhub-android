package secure

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Fixture produced with the original AES-256-GCM v1 encoder: 32 bytes of 0x42,
// nonce 000102030405060708090a0b, plaintext secret123. No production key is used.
const legacyCipher = "v1:AAECAwQFBgcICQoLdrvyr9RYwzmuYx22FFZDLVfplV+TcQ6GLg"

func TestLegacyCipherAndKeyFileCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	key := bytes.Repeat([]byte{0x42}, 32)
	if err := os.WriteFile(path, key, 0600); err != nil {
		t.Fatal(err)
	}
	k, err := LoadKeyring(path)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := k.DecryptBytes([]byte(legacyCipher))
	if err != nil || string(plain) != "secret123" {
		t.Fatal("legacy cipher not decoded", err)
	}
	modern, err := k.EncryptBytes(plain)
	if err != nil {
		t.Fatal(err)
	}
	oldAPI, err := k.Decrypt(string(modern))
	if err != nil || oldAPI != "secret123" {
		t.Fatal("byte API changed wire format", err)
	}
	reread, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(key, reread) {
		t.Fatal("key file changed")
	}
	modern[len(modern)-2] ^= 1
	if _, err := k.DecryptBytes(modern); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}
