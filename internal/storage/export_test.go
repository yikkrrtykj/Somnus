package storage

import (
	"bytes"
	"context"
	"io"
)

// Test-only helpers.

// VerifyBackup authenticates the manifest, checks the ciphertext hash and
// size, decrypts into memory (bounded by maxBytes) and checks integrity,
// foreign keys and schema version on an in-memory database.
//
// lockRoot is the backup directory whose lock serialises plaintext-holding
// operations (normally the configured backup directory); "" skips locking.
func VerifyBackup(ctx context.Context, dir string, signer Signer, maxBytes int64, lockRoot string) (BackupManifest, error) {
	if lockRoot != "" {
		lock, err := lockBackupRoot(ctx, lockRoot, BackupLockWait)
		if err != nil {
			return BackupManifest{}, err
		}
		defer lock.Release()
	}
	return verifyLocked(ctx, dir, signer, maxBytes)
}

// encryptBytes writes the encrypted form of plain to w.
func encryptBytes(w io.Writer, plain []byte, id string, key []byte) error {
	e, err := newEncryptWriter(w, id, key, int64(len(plain)))
	if err != nil {
		return err
	}
	if _, err := e.Write(plain); err != nil {
		return err
	}
	return e.Close()
}

// decryptBytes authenticates and decrypts r into memory. It never returns
// partial plaintext and refuses output larger than maxPlain.
func decryptBytes(r io.Reader, id string, key []byte, maxPlain int64) ([]byte, error) {
	var out bytes.Buffer
	_, err := decryptStream(r, id, key, maxPlain, func(p []byte) error { out.Write(p); return nil })
	if err != nil {
		clear(out.Bytes())
		return nil, err
	}
	return out.Bytes(), nil
}

// ConnectionCounts returns how many writer and reader connections passed
// policy verification since open.
func (s *Store) ConnectionCounts() (writer, reader int64) {
	return s.writerConnects.Load(), s.readerConnects.Load()
}
