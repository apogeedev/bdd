package bdd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/apogeedev/bdd/internal/attachschema"
	"github.com/apogeedev/bdd/internal/sqlite"
)

// attachmentsApplicationID marks the attachments sidecar database with a
// stable, non-zero SQLite application ID (PRAGMA application_id), distinct
// from bdd.sqlite's application ID of 0, so the file is self-identifying.
// The value is arbitrary but fixed forever once shipped: the ASCII bytes
// "ATCH" read as a big-endian uint32.
const attachmentsApplicationID = 0x41544348

// defaultMaxAttachmentBytes is the per-attachment size cap AddAttachment
// enforces when ConfigKeyAttachmentMaxBytes has never been set.
const defaultMaxAttachmentBytes = 10 * 1024 * 1024

// Attachment is one binary artifact attached to a card. AddAttachment,
// Attachments, and Attachment return only this metadata; the blob itself is
// fetched separately via AttachmentData, so listing a card's attachments
// never loads blob bytes into memory.
type Attachment struct {
	UUID      string
	CardID    string
	Filename  string
	MimeType  string
	Size      int64
	CreatedAt time.Time
}

// AddAttachment is the input to DB.AddAttachment.
type AddAttachment struct {
	CardID string
	// Filename is the attachment's display name; required.
	Filename string
	// MimeType, if set, is stored verbatim and never overridden by
	// sniffing. If empty, AddAttachment sniffs it from Data.
	MimeType string
	Data     []byte
}

// formatAttachmentTime renders t as UTC RFC3339 with a fixed-width 9-digit
// fractional-second component (unlike the shared formatTime/RFC3339Nano,
// which trims trailing zero digits). attachments.created_at is compared
// with a plain lexicographic ORDER BY, so two rows created within the same
// second must have their fractional seconds padded to equal width or the
// string comparison stops reflecting chronological order (e.g. ".5909"
// sorts after ".590958" even though it is earlier). parseTime still parses
// this format, since RFC3339Nano's ".999999999" layout accepts any number
// of fractional digits, fixed-width included.
func formatAttachmentTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
}

// attachmentsPath returns the sidecar database's path, alongside db's main
// database file.
func (db *DB) attachmentsPath() string {
	return filepath.Join(filepath.Dir(db.path), attachmentsFileName)
}

// attachmentsHandle returns the cached sidecar connection, opening it if
// necessary. A caller that finds no sidecar file and passes createIfMissing
// false returns (nil, nil) without creating anything or opening a
// connection, so a workspace that has never used attachments pays one
// os.Stat per call, never a database open or migration check. A caller that
// passes createIfMissing true creates the file on demand when absent.
//
// migrateIfExists governs whether an *already-existing* file gets migrated
// (and has its application_id adopted) before use; a brand-new file created
// by this call is always migrated regardless of migrateIfExists, since a
// freshly created file is never at CurrentVersion. Every write path
// (AddAttachment, RemoveAttachment, removeAttachmentsForCard) passes
// migrateIfExists true, because each can be handed a pre-existing but
// unmigrated sidecar — an empty file from an interrupted first create, or
// one written by an older build — and must leave it fully migrated and
// self-identifying before issuing its own statement. Pure read paths
// (Attachments, Attachment, AttachmentData) pass migrateIfExists false:
// a read must succeed against an already-current sidecar without
// attempting a write, since it may run against a read-only db; adopting a
// stale sidecar is a write caller's job, not a read caller's.
//
// The opened handle is cached on db and reused by every caller for the
// life of db, matching the prefixOnce lazy-init pattern in bdd.go (a plain
// mutex here rather than sync.Once, since a read must be able to observe
// the file appearing later without ever "using up" a Once on a false
// negative).
func (db *DB) attachmentsHandle(ctx context.Context, createIfMissing, migrateIfExists bool) (*sql.DB, error) {
	db.attachMu.Lock()
	defer db.attachMu.Unlock()

	if db.attachSQL != nil {
		return db.attachSQL, nil
	}

	path := db.attachmentsPath()
	exists := true
	if _, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("bdd: attachments: %w", err)
		}
		exists = false
	}
	if !exists && !createIfMissing {
		return nil, nil
	}

	if !exists {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("bdd: attachments: %w", err)
		}
	}

	sqlDB, err := sqlite.Open(ctx, path, sqlite.Options{Pool: sqlite.PoolOneShot, ReadOnly: db.opts.ReadOnly, SkipJournalMode: exists})
	if err != nil {
		return nil, fmt.Errorf("bdd: attachments: open %s: %w", path, err)
	}

	// A sidecar file can already exist but be behind CurrentVersion, or
	// missing its application_id: an empty file created by an
	// interrupted run, or one written by an older build. Every write
	// caller (AddAttachment, RemoveAttachment, removeAttachmentsForCard)
	// has already rejected a read-only db before reaching here, so this
	// Upgrade never runs against a read-only connection. A brand-new file
	// (!exists) is always migrated, since it starts at version 0
	// regardless of what the caller asked for; an existing file is
	// migrated only when the caller opted in via migrateIfExists.
	if !exists || migrateIfExists {
		if err := attachschema.Upgrade(ctx, sqlDB); err != nil {
			sqlDB.Close()
			return nil, fmt.Errorf("bdd: attachments: %w", err)
		}

		var appID int64
		if err := sqlDB.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
			sqlDB.Close()
			return nil, fmt.Errorf("bdd: attachments: %w", err)
		}
		if appID == 0 {
			if _, err := sqlDB.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d", attachmentsApplicationID)); err != nil {
				sqlDB.Close()
				return nil, fmt.Errorf("bdd: attachments: %w", err)
			}
		}
	}

	db.attachSQL = sqlDB
	return sqlDB, nil
}

// maxAttachmentBytes reads the effective per-attachment size cap: the
// ConfigKeyAttachmentMaxBytes override if set, else defaultMaxAttachmentBytes.
// A malformed or non-positive override is a ValidationError, never a silent
// fallback to the default.
func (db *DB) maxAttachmentBytes(ctx context.Context) (int64, error) {
	raw, err := db.ConfigGet(ctx, ConfigKeyAttachmentMaxBytes)
	if errors.Is(err, ErrNotFound) {
		return defaultMaxAttachmentBytes, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, &ValidationError{
			Fields: []string{"attachment.max_bytes"},
			Detail: fmt.Sprintf("config value attachment.max_bytes %q must be a positive integer", raw),
		}
	}
	return n, nil
}

// AddAttachment stores in.Data as a new attachment on in.CardID and returns
// its metadata. The returned UUID is a time-ordered UUIDv7, so UUIDs
// generated in sequence sort into creation order as strings. AddAttachment
// fails with ErrInvalidArgument if in.Data exceeds the configured size cap
// (see maxAttachmentBytes) and with ErrNotFound if in.CardID does not name
// an existing card.
func (db *DB) AddAttachment(ctx context.Context, in AddAttachment) (*Attachment, error) {
	var fields []string
	if in.CardID == "" {
		fields = append(fields, "card_id")
	}
	if in.Filename == "" {
		fields = append(fields, "filename")
	}
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}
	if !validateUTF8(in.Filename, in.MimeType) {
		return nil, fmt.Errorf("bdd: add attachment: filename and mime_type must be valid UTF-8: %w", ErrInvalidArgument)
	}

	if err := db.ready(); err != nil {
		return nil, err
	}
	if db.opts.ReadOnly {
		return nil, fmt.Errorf("bdd: add attachment: database is read-only: %w", ErrInvalidArgument)
	}

	var exists int
	if err := db.sql.QueryRowContext(ctx, `SELECT 1 FROM cards WHERE id = ?`, in.CardID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("bdd: card %s: %w", in.CardID, ErrNotFound)
		}
		return nil, fmt.Errorf("bdd: add attachment: %w", err)
	}

	limit, err := db.maxAttachmentBytes(ctx)
	if err != nil {
		return nil, err
	}
	if int64(len(in.Data)) > limit {
		return nil, fmt.Errorf("bdd: add attachment: %d bytes exceeds the %d byte limit: %w", len(in.Data), limit, ErrInvalidArgument)
	}

	mimeType := in.MimeType
	if mimeType == "" {
		mimeType = http.DetectContentType(in.Data)
	}

	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("bdd: add attachment: generating uuid: %w", err)
	}
	uuidStr := id.String()

	sqlDB, err := db.attachmentsHandle(ctx, true, true)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	nowStr := formatAttachmentTime(now)

	if err := sqlite.Retry(ctx, func() error {
		_, err := sqlDB.ExecContext(ctx, `INSERT INTO attachments (uuid, card_id, filename, mime_type, size, created_at, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			uuidStr, in.CardID, in.Filename, mimeType, int64(len(in.Data)), nowStr, in.Data)
		return err
	}); err != nil {
		return nil, fmt.Errorf("bdd: add attachment: %w", err)
	}

	return &Attachment{
		UUID:      uuidStr,
		CardID:    in.CardID,
		Filename:  in.Filename,
		MimeType:  mimeType,
		Size:      int64(len(in.Data)),
		CreatedAt: now,
	}, nil
}

// Attachments returns every attachment on cardID, metadata only, ordered
// oldest first. It returns an empty (non-nil) slice, not an error, both for
// a card with no attachments and for a card ID that does not exist. If the
// workspace has never stored an attachment, Attachments returns without
// opening a database connection to the sidecar file.
func (db *DB) Attachments(ctx context.Context, cardID string) ([]Attachment, error) {
	if err := db.ready(); err != nil {
		return nil, err
	}

	sqlDB, err := db.attachmentsHandle(ctx, false, false)
	if err != nil {
		return nil, err
	}
	if sqlDB == nil {
		return []Attachment{}, nil
	}

	rows, err := sqlDB.QueryContext(ctx, `SELECT uuid, card_id, filename, mime_type, size, created_at FROM attachments WHERE card_id = ? ORDER BY created_at ASC, uuid ASC`, cardID)
	if err != nil {
		return nil, fmt.Errorf("bdd: attachments: %w", err)
	}
	defer rows.Close()

	out := []Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, fmt.Errorf("bdd: attachments: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("bdd: attachments: %w", err)
	}
	return out, nil
}

// Attachment returns one attachment's metadata by UUID.
func (db *DB) Attachment(ctx context.Context, uuidStr string) (*Attachment, error) {
	if err := db.ready(); err != nil {
		return nil, err
	}

	sqlDB, err := db.attachmentsHandle(ctx, false, false)
	if err != nil {
		return nil, err
	}
	if sqlDB == nil {
		return nil, fmt.Errorf("bdd: attachment %s: %w", uuidStr, ErrNotFound)
	}

	row := sqlDB.QueryRowContext(ctx, `SELECT uuid, card_id, filename, mime_type, size, created_at FROM attachments WHERE uuid = ?`, uuidStr)
	a, err := scanAttachment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("bdd: attachment %s: %w", uuidStr, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("bdd: attachment: %w", err)
	}
	return &a, nil
}

// AttachmentData returns the raw blob bytes stored for uuidStr.
func (db *DB) AttachmentData(ctx context.Context, uuidStr string) ([]byte, error) {
	if err := db.ready(); err != nil {
		return nil, err
	}

	sqlDB, err := db.attachmentsHandle(ctx, false, false)
	if err != nil {
		return nil, err
	}
	if sqlDB == nil {
		return nil, fmt.Errorf("bdd: attachment %s: %w", uuidStr, ErrNotFound)
	}

	var data []byte
	err = sqlDB.QueryRowContext(ctx, `SELECT data FROM attachments WHERE uuid = ?`, uuidStr).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("bdd: attachment %s: %w", uuidStr, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("bdd: attachment data: %w", err)
	}
	return data, nil
}

// RemoveAttachment deletes the attachment identified by uuidStr.
func (db *DB) RemoveAttachment(ctx context.Context, uuidStr string) error {
	if err := db.ready(); err != nil {
		return err
	}
	if db.opts.ReadOnly {
		return fmt.Errorf("bdd: remove attachment: database is read-only: %w", ErrInvalidArgument)
	}

	sqlDB, err := db.attachmentsHandle(ctx, false, true)
	if err != nil {
		return err
	}
	if sqlDB == nil {
		return fmt.Errorf("bdd: attachment %s: %w", uuidStr, ErrNotFound)
	}

	var res sql.Result
	if err := sqlite.Retry(ctx, func() error {
		var execErr error
		res, execErr = sqlDB.ExecContext(ctx, `DELETE FROM attachments WHERE uuid = ?`, uuidStr)
		return execErr
	}); err != nil {
		return fmt.Errorf("bdd: remove attachment: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("bdd: remove attachment: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("bdd: attachment %s: %w", uuidStr, ErrNotFound)
	}
	return nil
}

// removeAttachmentsForCard deletes every attachment belonging to cardID. It
// is a no-op, and never creates the sidecar file, if the sidecar does not
// exist. Called from DeleteCard (mutation.go) only after the card's own
// transaction has committed: see the ordering note at that call site.
func (db *DB) removeAttachmentsForCard(ctx context.Context, cardID string) error {
	sqlDB, err := db.attachmentsHandle(ctx, false, true)
	if err != nil {
		return err
	}
	if sqlDB == nil {
		return nil
	}
	return sqlite.Retry(ctx, func() error {
		_, err := sqlDB.ExecContext(ctx, `DELETE FROM attachments WHERE card_id = ?`, cardID)
		return err
	})
}

// attachmentRowScanner is satisfied by both *sql.Row and *sql.Rows, letting
// scanAttachment serve both a single-row lookup and a multi-row list.
type attachmentRowScanner interface {
	Scan(dest ...any) error
}

func scanAttachment(row attachmentRowScanner) (Attachment, error) {
	var a Attachment
	var createdAt string
	if err := row.Scan(&a.UUID, &a.CardID, &a.Filename, &a.MimeType, &a.Size, &createdAt); err != nil {
		return Attachment{}, err
	}
	t, err := parseTime(createdAt)
	if err != nil {
		return Attachment{}, err
	}
	a.CreatedAt = t
	return a, nil
}
