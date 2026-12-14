package bdd

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/apogeedev/bdd/internal/sqlite"
)

func newTestCard(t *testing.T, db *DB) string {
	t.Helper()
	card, err := db.CreateCard(context.Background(), CreateCard{Title: "Attachment target", Type: CardTypeChore, CreatedBy: "alice"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	return card.ID
}

func pngPayload() []byte {
	return []byte("\x89PNG\r\n\x1a\n" + "rest of a fake png body")
}

func TestAddAttachmentCreatesSidecarOnFirstAdd(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar exists before first AddAttachment: err = %v", err)
	}

	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "shot.png", Data: pngPayload()}); err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	if _, err := os.Stat(sidecar); err != nil {
		t.Fatalf("sidecar missing after AddAttachment: %v", err)
	}
}

func TestAddAttachmentUUIDv7CanonicalAndOrdered(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	a1, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "one.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}
	a2, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "two.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	for _, uuidStr := range []string{a1.UUID, a2.UUID} {
		if uuidStr != string(bytes.ToLower([]byte(uuidStr))) {
			t.Fatalf("uuid %q is not lowercase", uuidStr)
		}
		if len(uuidStr) != 36 || uuidStr[14] != '7' {
			t.Fatalf("uuid %q is not a canonical-form UUIDv7 (version nibble)", uuidStr)
		}
		variantNibble := uuidStr[19]
		if variantNibble != '8' && variantNibble != '9' && variantNibble != 'a' && variantNibble != 'b' {
			t.Fatalf("uuid %q does not carry the RFC 4122 variant", uuidStr)
		}
	}

	if !(a1.UUID < a2.UUID) {
		t.Fatalf("a1.UUID = %q, a2.UUID = %q: want a1 < a2 (creation order)", a1.UUID, a2.UUID)
	}
}

func TestAttachmentDataRoundTrip(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	small := []byte("hello attachment")
	big := make([]byte, 3*1024*1024)
	if _, err := rand.Read(big); err != nil {
		t.Fatalf("rand.Read() error = %v", err)
	}

	for _, payload := range [][]byte{small, big} {
		added, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "f.bin", MimeType: "application/octet-stream", Data: payload})
		if err != nil {
			t.Fatalf("AddAttachment() error = %v", err)
		}
		got, err := db.AttachmentData(ctx, added.UUID)
		if err != nil {
			t.Fatalf("AttachmentData() error = %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("AttachmentData() returned %d bytes, want %d bytes identical to input", len(got), len(payload))
		}
	}
}

func TestAttachmentsListsOldestFirstAndEmptyForUnknownCard(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	a1, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "a.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}
	a2, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "b.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	list, err := db.Attachments(ctx, cardID)
	if err != nil {
		t.Fatalf("Attachments() error = %v", err)
	}
	if len(list) != 2 || list[0].UUID != a1.UUID || list[1].UUID != a2.UUID {
		t.Fatalf("Attachments() = %+v, want [%s, %s] in order", list, a1.UUID, a2.UUID)
	}

	emptyExisting, err := db.Attachments(ctx, newTestCard(t, db))
	if err != nil {
		t.Fatalf("Attachments() on card with none: error = %v", err)
	}
	if len(emptyExisting) != 0 {
		t.Fatalf("Attachments() on card with none = %+v, want empty", emptyExisting)
	}

	emptyUnknown, err := db.Attachments(ctx, "bdd-does-not-exist")
	if err != nil {
		t.Fatalf("Attachments() on unknown card: error = %v", err)
	}
	if len(emptyUnknown) != 0 {
		t.Fatalf("Attachments() on unknown card = %+v, want empty", emptyUnknown)
	}
}

// TestFormatAttachmentTimeSortsChronologicallyDespiteVariableFractionWidth
// reproduces the exact scenario from review: RFC3339Nano trims trailing
// zero digits from the fractional-second component, so two real
// timestamps a few dozen microseconds apart within the same second -
// 2026-08-10T23:06:38.5909Z and 2026-08-10T23:06:38.590958Z - land at
// different string widths and sort out of chronological order under a
// plain lexicographic comparison ("5909" > "590958"). formatAttachmentTime
// must pad to a fixed width so ORDER BY created_at stays chronological.
func TestFormatAttachmentTimeSortsChronologicallyDespiteVariableFractionWidth(t *testing.T) {
	base := time.Date(2026, 8, 10, 23, 6, 38, 0, time.UTC)
	earlier := base.Add(590900000 * time.Nanosecond) // .5909   (trailing zeros trimmed by RFC3339Nano)
	later := base.Add(590958000 * time.Nanosecond)   // .590958

	fe := formatAttachmentTime(earlier)
	fl := formatAttachmentTime(later)

	if len(fe) != len(fl) {
		t.Fatalf("formatAttachmentTime widths differ: %q (%d) vs %q (%d), want equal width", fe, len(fe), fl, len(fl))
	}
	if !(fe < fl) {
		t.Fatalf("formatAttachmentTime(earlier) = %q, formatAttachmentTime(later) = %q; want earlier < later lexicographically", fe, fl)
	}

	reparsedEarlier, err := parseTime(fe)
	if err != nil {
		t.Fatalf("parseTime(%q) error = %v", fe, err)
	}
	if !reparsedEarlier.Equal(earlier) {
		t.Fatalf("parseTime(formatAttachmentTime(earlier)) = %v, want %v", reparsedEarlier, earlier)
	}
}

// TestAttachmentsOrdersByTimestampNotInsertionOrCreationUUID inserts rows
// directly with crafted, sub-second-apart created_at values (the same
// variable-width-fraction pair from review) in reverse chronological
// insertion order, and with UUIDs that are deliberately time-inverted
// relative to created_at. If Attachments's ORDER BY relied on insertion
// order, rowid, or fell back to the UUID tie-breaker for its primary
// ordering, this would return the rows out of chronological order; it must
// instead order strictly by created_at.
func TestAttachmentsOrdersByTimestampNotInsertionOrCreationUUID(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	sqlDB, err := db.attachmentsHandle(ctx, true, true)
	if err != nil {
		t.Fatalf("attachmentsHandle() error = %v", err)
	}

	base := time.Date(2026, 8, 10, 23, 6, 38, 0, time.UTC)
	earlierTime := base.Add(590900000 * time.Nanosecond) // .5909
	laterTime := base.Add(590958000 * time.Nanosecond)   // .590958

	uuidForLater, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7() error = %v", err)
	}
	uuidForEarlier, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7() error = %v", err)
	}
	// uuidForLater was generated first, so it sorts before uuidForEarlier
	// as a string; pairing it with the later created_at value means a
	// UUID-based (or insertion-order) sort would put it first, the wrong
	// answer.
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO attachments (uuid, card_id, filename, mime_type, size, created_at, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuidForLater.String(), cardID, "later.png", "image/png", int64(len(pngPayload())), formatAttachmentTime(laterTime), pngPayload()); err != nil {
		t.Fatalf("insert later row: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO attachments (uuid, card_id, filename, mime_type, size, created_at, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuidForEarlier.String(), cardID, "earlier.png", "image/png", int64(len(pngPayload())), formatAttachmentTime(earlierTime), pngPayload()); err != nil {
		t.Fatalf("insert earlier row: %v", err)
	}

	list, err := db.Attachments(ctx, cardID)
	if err != nil {
		t.Fatalf("Attachments() error = %v", err)
	}
	if len(list) != 2 || list[0].UUID != uuidForEarlier.String() || list[1].UUID != uuidForLater.String() {
		t.Fatalf("Attachments() = %+v, want [earlier(%s), later(%s)] in chronological order", list, uuidForEarlier, uuidForLater)
	}
}

func TestAttachmentsAndAttachmentReturnMetadataOnly(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	payload := make([]byte, 2*1024*1024)
	added, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "big.bin", MimeType: "application/octet-stream", Data: payload})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}
	if added.Size != int64(len(payload)) {
		t.Fatalf("added.Size = %d, want %d", added.Size, len(payload))
	}

	list, err := db.Attachments(ctx, cardID)
	if err != nil {
		t.Fatalf("Attachments() error = %v", err)
	}
	if len(list) != 1 || list[0].Size != int64(len(payload)) {
		t.Fatalf("Attachments() = %+v, want one entry with Size %d", list, len(payload))
	}

	got, err := db.Attachment(ctx, added.UUID)
	if err != nil {
		t.Fatalf("Attachment() error = %v", err)
	}
	if got.Size != int64(len(payload)) {
		t.Fatalf("Attachment().Size = %d, want %d", got.Size, len(payload))
	}
}

func TestAttachmentAndAttachmentDataUnknownUUID(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	// Force the sidecar to exist so these lookups exercise "row missing",
	// not "file missing".
	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "x.png", Data: pngPayload()}); err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	const unknown = "01111111-1111-7111-8111-111111111111"

	if _, err := db.Attachment(ctx, unknown); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Attachment(unknown) error = %v, want ErrNotFound", err)
	}
	if _, err := db.AttachmentData(ctx, unknown); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AttachmentData(unknown) error = %v, want ErrNotFound", err)
	}
}

func TestRemoveAttachment(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	added, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "x.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	if err := db.RemoveAttachment(ctx, added.UUID); err != nil {
		t.Fatalf("RemoveAttachment() error = %v", err)
	}
	if _, err := db.Attachment(ctx, added.UUID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Attachment() after remove: error = %v, want ErrNotFound", err)
	}
	if err := db.RemoveAttachment(ctx, added.UUID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveAttachment() on already-removed uuid: error = %v, want ErrNotFound", err)
	}
	if err := db.RemoveAttachment(ctx, "01111111-1111-7111-8111-111111111111"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveAttachment() on unknown uuid: error = %v, want ErrNotFound", err)
	}
}

func TestAddAttachmentUnknownCardIsNotFoundNoOrphan(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: "bdd-does-not-exist", Filename: "x.png", Data: pngPayload()}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AddAttachment() with unknown card: error = %v, want ErrNotFound", err)
	}

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar created despite AddAttachment failing: err = %v", err)
	}
}

func TestAddAttachmentSizeCapDefault(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	atLimit := make([]byte, defaultMaxAttachmentBytes)
	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "at-limit.bin", MimeType: "application/octet-stream", Data: atLimit}); err != nil {
		t.Fatalf("AddAttachment() at exactly the default limit: error = %v", err)
	}

	overLimit := make([]byte, defaultMaxAttachmentBytes+1)
	_, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "over-limit.bin", MimeType: "application/octet-stream", Data: overLimit})
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("AddAttachment() one byte over the default limit: error = %v, want ErrInvalidArgument", err)
	}
	wantSize := defaultMaxAttachmentBytes + 1
	if !strings.Contains(err.Error(), strconv.Itoa(wantSize)) || !strings.Contains(err.Error(), strconv.Itoa(defaultMaxAttachmentBytes)) {
		t.Fatalf("AddAttachment() over-limit error = %q, want it to name both %d and %d", err.Error(), wantSize, defaultMaxAttachmentBytes)
	}
}

func TestAddAttachmentSizeCapConfigOverride(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	if err := db.ConfigSet(ctx, ConfigKeyAttachmentMaxBytes, "1024", "alice"); err != nil {
		t.Fatalf("ConfigSet() error = %v", err)
	}

	over := make([]byte, 2000)
	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "over.bin", MimeType: "application/octet-stream", Data: over}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("AddAttachment() 2000 bytes with 1024 cap: error = %v, want ErrInvalidArgument", err)
	}

	under := make([]byte, 1000)
	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "under.bin", MimeType: "application/octet-stream", Data: under}); err != nil {
		t.Fatalf("AddAttachment() 1000 bytes with 1024 cap: error = %v", err)
	}
}

func TestAddAttachmentSizeCapMalformedConfig(t *testing.T) {
	for _, value := range []string{"not-a-number", "-5", "0"} {
		t.Run(value, func(t *testing.T) {
			db := newTestDB(t)
			ctx := context.Background()
			cardID := newTestCard(t, db)

			if err := db.ConfigSet(ctx, ConfigKeyAttachmentMaxBytes, value, "alice"); err != nil {
				t.Fatalf("ConfigSet() error = %v", err)
			}

			_, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "x.bin", MimeType: "application/octet-stream", Data: []byte("hi")})
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("AddAttachment() with attachment.max_bytes=%q: error = %v, want *ValidationError", value, err)
			}
		})
	}
}

func TestAddAttachmentMimeSniffing(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	png, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "shot.png", Data: []byte("\x89PNG\r\n\x1a\n" + "body")})
	if err != nil {
		t.Fatalf("AddAttachment(png) error = %v", err)
	}
	if png.MimeType != "image/png" {
		t.Fatalf("png.MimeType = %q, want image/png", png.MimeType)
	}

	jpeg, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "shot.jpg", Data: []byte("\xff\xd8\xff\xe0" + "body")})
	if err != nil {
		t.Fatalf("AddAttachment(jpeg) error = %v", err)
	}
	if jpeg.MimeType != "image/jpeg" {
		t.Fatalf("jpeg.MimeType = %q, want image/jpeg", jpeg.MimeType)
	}

	unknown, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "blob", Data: []byte{0x00, 0x01, 0x02, 0x03}})
	if err != nil {
		t.Fatalf("AddAttachment(unknown) error = %v", err)
	}
	if unknown.MimeType != "application/octet-stream" {
		t.Fatalf("unknown.MimeType = %q, want application/octet-stream", unknown.MimeType)
	}

	explicit, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "shot.png", MimeType: "application/x-custom", Data: []byte("\x89PNG\r\n\x1a\n" + "body")})
	if err != nil {
		t.Fatalf("AddAttachment(explicit) error = %v", err)
	}
	if explicit.MimeType != "application/x-custom" {
		t.Fatalf("explicit.MimeType = %q, want application/x-custom (not overridden by sniffing)", explicit.MimeType)
	}
}

func TestDeleteCardCascadesAttachments(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	added, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "x.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	if _, err := db.DeleteCard(ctx, cardID, "alice", true); err != nil {
		t.Fatalf("DeleteCard() error = %v", err)
	}

	if _, err := db.Attachment(ctx, added.UUID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Attachment() after DeleteCard: error = %v, want ErrNotFound", err)
	}
}

func TestDeleteCardWithNoAttachmentsDoesNotCreateSidecar(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	if _, err := db.DeleteCard(ctx, cardID, "alice", true); err != nil {
		t.Fatalf("DeleteCard() error = %v", err)
	}

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar created by deleting a card with no attachments: err = %v", err)
	}
}

func TestAttachmentsDoesNotOpenSidecarWhenAbsent(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	if _, err := db.Attachments(ctx, cardID); err != nil {
		t.Fatalf("Attachments() error = %v", err)
	}

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar created by a read on an attachment-free workspace: err = %v", err)
	}
}

func TestAddAttachmentMigratesExistingVersionZeroSidecar(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	// Simulate a sidecar file that exists on disk but was never migrated:
	// an interrupted run, or a file left behind by a build that predates
	// the attachments table. Opening it directly (bypassing AddAttachment)
	// and closing it immediately leaves a valid, empty SQLite file at
	// PRAGMA user_version = 0, with no attachments table.
	raw, err := sqlite.Open(ctx, sidecar, sqlite.Options{Pool: sqlite.PoolOneShot})
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("raw.Close() error = %v", err)
	}

	added, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "shot.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() against an unmigrated existing sidecar: error = %v", err)
	}

	got, err := db.AttachmentData(ctx, added.UUID)
	if err != nil {
		t.Fatalf("AttachmentData() error = %v", err)
	}
	if !bytes.Equal(got, pngPayload()) {
		t.Fatalf("AttachmentData() = %v, want %v", got, pngPayload())
	}
}

func TestAddAttachmentAssignsApplicationIDToAdoptedZeroIDSidecar(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cardID := newTestCard(t, db)

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	// Same setup as TestAddAttachmentMigratesExistingVersionZeroSidecar:
	// an interrupted run leaves a valid, empty SQLite file with
	// application_id left at SQLite's default of 0.
	raw, err := sqlite.Open(ctx, sidecar, sqlite.Options{Pool: sqlite.PoolOneShot})
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("raw.Close() error = %v", err)
	}

	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: cardID, Filename: "shot.png", Data: pngPayload()}); err != nil {
		t.Fatalf("AddAttachment() against an adopted sidecar: error = %v", err)
	}
	db.Close()

	verify, err := sqlite.Open(ctx, sidecar, sqlite.Options{Pool: sqlite.PoolOneShot, ReadOnly: true})
	if err != nil {
		t.Fatalf("sqlite.Open() for verification: error = %v", err)
	}
	defer verify.Close()

	var appID int64
	if err := verify.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		t.Fatalf("PRAGMA application_id: error = %v", err)
	}
	if appID != attachmentsApplicationID {
		t.Fatalf("adopted sidecar PRAGMA application_id = %d, want %d", appID, attachmentsApplicationID)
	}
}

func TestRemoveAttachmentMigratesExistingVersionZeroSidecar(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	sidecar := filepath.Join(filepath.Dir(db.Path()), attachmentsFileName)
	// Same setup as TestAddAttachmentMigratesExistingVersionZeroSidecar:
	// a valid, empty SQLite file at PRAGMA user_version = 0, with no
	// attachments table, simulating an interrupted first create.
	// RemoveAttachment previously opened the sidecar with
	// attachmentsHandle(ctx, false) (skipping migration) and hit "no
	// such table: attachments" instead of ErrNotFound.
	raw, err := sqlite.Open(ctx, sidecar, sqlite.Options{Pool: sqlite.PoolOneShot})
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("raw.Close() error = %v", err)
	}

	if err := db.RemoveAttachment(ctx, "unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveAttachment() against an unmigrated existing sidecar: error = %v, want ErrNotFound", err)
	}
}

func TestReadOnlyDBRejectsWritesButAllowsReads(t *testing.T) {
	dir := t.TempDir()
	writable, err := Init(context.Background(), InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	ctx := context.Background()
	card, err := writable.CreateCard(ctx, CreateCard{Title: "target", Type: CardTypeChore, CreatedBy: "alice"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	added, err := writable.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "x.png", Data: pngPayload()})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}
	writable.Close()

	ro, err := Open(ctx, OpenOptions{Workspace: dir, ReadOnly: true})
	if err != nil {
		t.Fatalf("Open(ReadOnly) error = %v", err)
	}
	t.Cleanup(func() { ro.Close() })

	if _, err := ro.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "y.png", Data: pngPayload()}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("AddAttachment() on read-only DB: error = %v, want ErrInvalidArgument", err)
	}
	if err := ro.RemoveAttachment(ctx, added.UUID); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("RemoveAttachment() on read-only DB: error = %v, want ErrInvalidArgument", err)
	}

	if _, err := ro.Attachments(ctx, card.ID); err != nil {
		t.Fatalf("Attachments() on read-only DB: error = %v", err)
	}
	if _, err := ro.Attachment(ctx, added.UUID); err != nil {
		t.Fatalf("Attachment() on read-only DB: error = %v", err)
	}
	if _, err := ro.AttachmentData(ctx, added.UUID); err != nil {
		t.Fatalf("AttachmentData() on read-only DB: error = %v", err)
	}
}
