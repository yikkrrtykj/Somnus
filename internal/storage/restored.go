package storage

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/legacy"
)

// restoredMark is the application_id a restored database starts with: the
// data in it was live somewhere else or earlier, so what it says about
// sending messages out is confirmed once by a person first. It lives in the
// file header, so it stays with the file wherever it is moved, on any schema.
const restoredMark = 0x534d4e52 // "SMNR"

// markRestored writes the mark into a database file nobody has open
// (application_id: bytes 68..71 of the SQLite header, big-endian).
func markRestored(f *os.File) error {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], restoredMark)
	if _, err := f.WriteAt(b[:], 68); err != nil {
		return err
	}
	return f.Sync()
}

// Restored reports whether this database came from a backup and was not
// confirmed since.
func (s *Store) Restored(ctx context.Context) (bool, error) {
	var id int64
	err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&id)
	})
	return id == restoredMark || id == legacy.RestoredMark, err
}

// ConfirmRestored clears the mark.
func (s *Store) ConfirmRestored(ctx context.Context) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `PRAGMA application_id = 0`)
		return err
	})
}
