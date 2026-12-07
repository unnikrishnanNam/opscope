package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// KeyFile is the file in the data folder that holds the key Opscope hashes
// ConfigMap and Secret values with.
const KeyFile = "hash.key"

const keyBytes = 32

// HashKey reads the key Opscope hashes ConfigMap and Secret values with
// from dir, making it the first time: 32 random bytes, hex-encoded, in a
// file only Opscope's user can read. With the hashes keyed, a copy of the
// database alone can't be used to guess a weak value offline.
func HashKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, KeyFile)
	if key, err := readKey(path); !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	key := make([]byte, keyBytes)
	rand.Read(key)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return readKey(path) // made by another start in the meantime
	}
	if err != nil {
		return nil, fmt.Errorf("making the hash key: %w", err)
	}
	if _, err := f.WriteString(hex.EncodeToString(key) + "\n"); err != nil {
		f.Close()
		os.Remove(path)
		return nil, fmt.Errorf("making the hash key: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return nil, fmt.Errorf("making the hash key: %w", err)
	}
	return key, nil
}

func readKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != keyBytes {
		return nil, fmt.Errorf("%s isn't a hash key Opscope made: want %d hex-encoded bytes", path, keyBytes)
	}
	return key, nil
}
