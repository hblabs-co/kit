//go:build !unix

package filestore

import (
	"os"
	"path/filepath"
)

// Without flock there is no crash-safe lock; the file is only a marker.
// Only Linux and macOS lock the data directory.
func lockDir(dir string) (*os.File, error) {
	return os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
}

func unlockDir(f *os.File) { _ = f.Close() }
