// Package sqlite provides a SQLite-backed Store implementation using the
// pure-Go modernc.org/sqlite driver (no CGO), so cross-compilation and
// scratch Docker images work out of the box.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"github.com/todarchy/todarchy-server/internal/store"
)

const schema = `
CREATE TABLE IF NOT EXISTS docs (
    id         TEXT    PRIMARY KEY,
    blob       BLOB    NOT NULL,
    etag       TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS docs_updated_at ON docs(updated_at);
`

type Store struct {
	db *sql.DB
}

// Open opens (or creates) a SQLite database at path and applies the
// schema and recommended pragmas.
func Open(path string) (*Store, error) {
	// _busy_timeout avoids SQLITE_BUSY errors under brief write
	// contention; _txlock=immediate makes transactions acquire the
	// write lock up front so PUT + If-Match is race-free.
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(on)&_pragma=busy_timeout(5000)&_txlock=immediate", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// A single writer is enough for WAL and avoids lock churn.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Get(ctx context.Context, id string) (*store.Doc, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, blob, etag, updated_at, created_at FROM docs WHERE id = ?`, id)
	return scanDoc(row)
}

func (s *Store) Put(ctx context.Context, id string, blob []byte, ifMatch *string) (*store.Doc, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var currentETag sql.NullString
	var createdAt sql.NullInt64
	err = tx.QueryRowContext(ctx,
		`SELECT etag, created_at FROM docs WHERE id = ?`, id).Scan(&currentETag, &createdAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	exists := err == nil

	if ifMatch != nil {
		current := ""
		if exists {
			current = currentETag.String
		}
		if *ifMatch != current {
			return nil, store.ErrETagMismatch
		}
	}

	etag := store.ComputeETag(blob)
	nowMs := time.Now().UnixMilli()
	created := nowMs
	if exists {
		created = createdAt.Int64
	}

	_, err = tx.ExecContext(ctx, `
        INSERT INTO docs (id, blob, etag, updated_at, created_at)
        VALUES (?, ?, ?, ?, ?)
        ON CONFLICT(id) DO UPDATE SET
            blob = excluded.blob,
            etag = excluded.etag,
            updated_at = excluded.updated_at`,
		id, blob, etag, nowMs, created)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &store.Doc{
		ID:        id,
		Blob:      blob,
		ETag:      etag,
		UpdatedAt: time.UnixMilli(nowMs),
		CreatedAt: time.UnixMilli(created),
	}, nil
}

func (s *Store) Delete(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM docs WHERE id = ?`, id)
	return err
}

func (s *Store) Stats(ctx context.Context) (store.Stats, error) {
	var st store.Stats
	var oldest sql.NullInt64
	var total sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(LENGTH(blob)), 0), MIN(created_at) FROM docs`,
	).Scan(&st.DocCount, &total, &oldest)
	if err != nil {
		return st, err
	}
	st.TotalBytes = total.Int64
	if oldest.Valid {
		st.Oldest = time.UnixMilli(oldest.Int64)
	}
	return st, nil
}

func (s *Store) Purge(ctx context.Context, olderThan time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM docs WHERE updated_at < ?`, olderThan.UnixMilli())
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanDoc(r scanner) (*store.Doc, error) {
	var d store.Doc
	var updatedMs, createdMs int64
	err := r.Scan(&d.ID, &d.Blob, &d.ETag, &updatedMs, &createdMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.UpdatedAt = time.UnixMilli(updatedMs)
	d.CreatedAt = time.UnixMilli(createdMs)
	return &d, nil
}
