package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestHashKey(t *testing.T) {
	dir := t.TempDir()
	key, err := HashKey(dir)
	if err != nil || len(key) != keyBytes {
		t.Fatal(key, err)
	}
	info, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the key file should be readable only by its owner: %v %v", info.Mode(), err)
	}
	again, err := HashKey(dir)
	if err != nil || !bytes.Equal(again, key) {
		t.Error("the key should be read back, not made again")
	}

	other := t.TempDir()
	os.WriteFile(filepath.Join(other, KeyFile), []byte("not a key\n"), 0o600)
	if _, err := HashKey(other); err == nil {
		t.Error("a file that isn't a key should be an error, not replaced")
	}
	if b, _ := os.ReadFile(filepath.Join(other, KeyFile)); string(b) != "not a key\n" {
		t.Error("the file should be left as it was")
	}
}
