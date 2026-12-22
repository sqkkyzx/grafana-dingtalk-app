// Package delivery persists card notifications and their delivery state.
package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	firing   = "firing"
	resolved = "resolved"

	queued   = "queued"
	sent     = "sent"
	retrying = "retrying"
	failed   = "failed"
	skipped  = "skipped"

	maxAttempts = 5
	sendTimeout = 30 * time.Second
	leasePeriod = time.Minute
	dbTimeout   = 5 * time.Second
)

var (
	ErrNotFound  = errors.New("delivery record not found")
	ErrNotFailed = errors.New("delivery record is not failed")
)

type Event struct {
	ID, Channel, GroupID, TemplateID, ClientID, Status, Title string
	Fields                                                    map[string]string
	IgnoreRepeat                                              bool `json:"-"`
}

type Record struct {
	ID         string    `json:"id"`
	Channel    string    `json:"channel"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Delivery   string    `json:"delivery"`
	Attempts   int       `json:"attempts"`
	Error      string    `json:"error"`
	CanConfirm bool      `json:"canConfirm"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type Store struct {
	db  *sql.DB
	now func() time.Time
}

// event is the latest desired card. pending_event freezes the attempted payload
// while the network call runs, and preserves the first create across retries.
const schema = `
CREATE TABLE IF NOT EXISTS deliveries (
    id TEXT PRIMARY KEY NOT NULL,
    status TEXT NOT NULL,
    event BLOB NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    delivery TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    pending_event BLOB,
    pending_revision INTEGER NOT NULL DEFAULT 0,
    lease_until INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    last_failure TEXT NOT NULL DEFAULT '',
    next_attempt INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS deliveries_ready ON deliveries (next_attempt, updated_at, id)
    WHERE delivery IN ('queued', 'retrying');
CREATE INDEX IF NOT EXISTS deliveries_recent ON deliveries (updated_at DESC, id);
CREATE INDEX IF NOT EXISTS deliveries_created ON deliveries (created_at) WHERE created_at > 0;
`

const canConfirm = `created_at = 0 AND delivery = 'failed' AND coalesce(length(pending_event), 0) > 0
	AND last_failure IN ('` + string(ErrCardAlreadyExists) + `', '` + string(ErrOutcomeUnknown) + `')`

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("delivery database path is empty")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve delivery database path: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open delivery database file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("close delivery database file: %w", err)
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	uri.RawQuery = url.Values{
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", dbTimeout.Milliseconds())},
		"_txlock": {"immediate"},
	}.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("open delivery database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := enableWAL(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize delivery database journal: %w", err)
	}
	if err := initializeSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize delivery database schema: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

func enableWAL(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var mode string
		err := db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&mode)
		if err == nil {
			if mode != "wal" {
				return errors.New("delivery database could not enable WAL")
			}
			return nil
		}
		// A simultaneous initial open can race the journal mode change.
		// SQLite can return BUSY immediately here despite busy_timeout.
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-ticker.C:
		}
	}
}

func initializeSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	var hasFailureColumn bool
	if err := tx.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM pragma_table_info('deliveries') WHERE name = 'last_failure'
	)`).Scan(&hasFailureColumn); err != nil {
		return err
	}
	if !hasFailureColumn {
		if _, err := tx.Exec(`ALTER TABLE deliveries ADD COLUMN last_failure TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error {
	return s.db.Close()
}

// Enqueue applies the entire batch in the order supplied or leaves it unchanged.
func (s *Store) Enqueue(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delivery enqueue: %w", err)
	}
	defer tx.Rollback()
	now := s.now().UnixNano()
	for _, event := range events {
		if event.ID == "" || (event.Status != firing && event.Status != resolved) {
			return errors.New("delivery event needs an ID and a firing or resolved status")
		}
		if err := enqueue(ctx, tx, event, now); err != nil {
			return fmt.Errorf("enqueue delivery event: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delivery enqueue: %w", err)
	}
	return nil
}

func enqueue(ctx context.Context, tx *sql.Tx, event Event, now int64) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	var status string
	var previous, pending []byte
	var createdAt, leaseUntil int64
	err = tx.QueryRowContext(ctx, `
		SELECT status, event, pending_event, created_at, lease_until FROM deliveries WHERE id = ?`, event.ID,
	).Scan(&status, &previous, &pending, &createdAt, &leaseUntil)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		delivery := queued
		if event.Status == resolved {
			delivery = skipped
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO deliveries
			(id, status, event, delivery, next_attempt, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			event.ID, event.Status, payload, delivery, now, now)
		return err
	case err != nil:
		return err
	case status == resolved || (event.Status == firing && (event.IgnoreRepeat || bytes.Equal(previous, payload))):
		return nil
	case leaseUntil != 0 || (createdAt == 0 && len(pending) > 0):
		// An attempted create may have reached DingTalk. Wait for its result
		// or retry that same create before applying a newer card state.
		_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status = ?, event = ?,
			revision = revision + 1, updated_at = ? WHERE id = ?`, event.Status, payload, now, event.ID)
		return err
	}
	delivery := queued
	if event.Status == resolved && createdAt == 0 {
		delivery = skipped
	}
	_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status = ?, event = ?, revision = revision + 1,
		delivery = ?, pending_event = NULL, pending_revision = 0, attempts = 0, last_failure = '',
		next_attempt = ?, updated_at = ?
		WHERE id = ?`, event.Status, payload, delivery, now, now, event.ID)
	return err
}

// List returns the newest visible records. A nonpositive limit returns no records.
func (s *Store) List(ctx context.Context, limit int) ([]Record, error) {
	records := make([]Record, 0)
	if limit <= 0 {
		return records, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, json_extract(CAST(event AS TEXT), '$.Channel'),
		json_extract(CAST(event AS TEXT), '$.Title'), status, delivery, attempts, last_failure, updated_at,
		(`+canConfirm+`)
		FROM deliveries ORDER BY updated_at DESC, id LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list delivery records: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var record Record
		var failure Failure
		var updatedAt int64
		if err := rows.Scan(&record.ID, &record.Channel, &record.Title, &record.Status, &record.Delivery,
			&record.Attempts, &failure, &updatedAt, &record.CanConfirm); err != nil {
			return nil, fmt.Errorf("read delivery record: %w", err)
		}
		if record.Delivery == failed || record.Delivery == retrying {
			record.Error = failure.Error()
		}
		record.UpdatedAt = time.Unix(0, updatedAt).UTC()
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list delivery records: %w", err)
	}
	return records, nil
}

// CountCreatedSince counts cards whose first create succeeded at or after since.
func (s *Store) CountCreatedSince(ctx context.Context, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM deliveries WHERE created_at > 0 AND created_at >= ?`,
		since.UnixNano()).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count delivered cards: %w", err)
	}
	return count, nil
}

func (s *Store) Retry(ctx context.Context, id string) error {
	now := s.now().UnixNano()
	result, err := s.db.ExecContext(ctx, `UPDATE deliveries SET delivery = 'queued', attempts = 0,
		last_failure = '', next_attempt = ?, updated_at = ? WHERE id = ? AND delivery = 'failed'`, now, now, id)
	if err != nil {
		return fmt.Errorf("retry delivery record: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil || updated == 1 {
		return err
	}
	var found string
	err = s.db.QueryRowContext(ctx, `SELECT id FROM deliveries WHERE id = ?`, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check delivery record: %w", err)
	}
	return ErrNotFailed
}

// Confirm records an administrator's verification that the initial create
// reached DingTalk. The latest desired state is then delivered as an update.
func (s *Store) Confirm(ctx context.Context, id string) error {
	now := s.now().UnixNano()
	result, err := s.db.ExecContext(ctx, `UPDATE deliveries SET created_at = ?1, delivery = 'queued',
		pending_event = NULL, pending_revision = 0, lease_until = 0, attempts = 0, last_failure = '',
		next_attempt = ?1, updated_at = ?1 WHERE id = ?2 AND (`+canConfirm+`)`, now, id)
	if err != nil {
		return fmt.Errorf("confirm delivery record: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read delivery confirmation result: %w", err)
	}
	if updated == 0 {
		return ErrNotFailed
	}
	return nil
}

// Prune removes completed, resolved records past the retention boundary.
func (s *Store) Prune(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM deliveries
		WHERE status = 'resolved' AND delivery IN ('sent', 'skipped') AND updated_at < ?`, before.UnixNano())
	if err != nil {
		return fmt.Errorf("prune delivery records: %w", err)
	}
	return nil
}
