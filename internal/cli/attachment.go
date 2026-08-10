package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/viq111/bdd"
)

// runAttachment implements the `bdd attachment` group's fallback dispatch
// for a missing or unknown subcommand; matched subcommands (add, save,
// show, remove) are routed directly to their leaf by cobra and never reach
// here.
func runAttachment(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) == 0 {
		s.Errorf("bdd: attachment: missing subcommand (add, save, show, remove)\n")
		return ExitUsage
	}
	s.Errorf("bdd: attachment: unknown subcommand %q\n", args[0])
	return ExitUsage
}

// AttachmentResult is the JSON/human result of `bdd attachment add`,
// `bdd attachment show` (metadata form), and each entry of the attachments
// section embedded in `bdd show`. It never carries the blob itself; that is
// fetched separately by `bdd attachment show --data`.
type AttachmentResult struct {
	UUID      string `json:"uuid"`
	CardID    string `json:"card_id"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	Size      int64  `json:"size"`
	CreatedAt string `json:"created_at"`
}

func toAttachmentResult(a bdd.Attachment) AttachmentResult {
	return AttachmentResult{
		UUID:      a.UUID,
		CardID:    a.CardID,
		Filename:  a.Filename,
		MimeType:  a.MimeType,
		Size:      a.Size,
		CreatedAt: formatTimestamp(a.CreatedAt),
	}
}

func toAttachmentResults(attachments []bdd.Attachment) []AttachmentResult {
	out := make([]AttachmentResult, len(attachments))
	for i, a := range attachments {
		out[i] = toAttachmentResult(a)
	}
	return out
}

// formatAttachmentSize renders n bytes as a compact human-readable size
// (bytes exactly below 1 KB, otherwise one decimal place at the largest
// unit that fits).
func formatAttachmentSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// runAttachmentAdd implements `bdd attachment add <card_id> <path>` and
// `bdd attachment add <card_id> - --filename <name> [--mime <type>]`.
func runAttachmentAdd(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) < 2 {
		s.Errorf("bdd: attachment add: card id and path are required\n")
		return ExitUsage
	}
	cardID, path := args[0], args[1]
	if len(args) > 2 {
		s.Errorf("bdd: attachment add: unexpected argument %q\n", args[2])
		return ExitUsage
	}

	fs := cmd.Flags()
	filenameFlag, haveFilename := flagString(fs, "filename")
	mimeType, _ := flagString(fs, "mime")

	var data []byte
	var filename string
	if path == "-" {
		if !haveFilename {
			s.Errorf("bdd: attachment add: --filename is required when reading from stdin\n")
			return ExitUsage
		}
		filename = filenameFlag
		raw, err := io.ReadAll(s.Stdin)
		if err != nil {
			s.Errorf("bdd: attachment add: reading stdin: %v\n", err)
			return ExitOther
		}
		data = raw
	} else {
		raw, err := os.ReadFile(path)
		if err != nil {
			s.Errorf("bdd: attachment add: reading %s: %v\n", path, err)
			return ExitOther
		}
		data = raw
		filename = filepath.Base(path)
		if haveFilename {
			filename = filenameFlag
		}
	}

	ctx := context.Background()
	db, code := openDB(ctx, g, "attachment add", s)
	if db == nil {
		return code
	}
	defer db.Close()

	a, err := db.AddAttachment(ctx, bdd.AddAttachment{CardID: cardID, Filename: filename, MimeType: mimeType, Data: data})
	if err != nil {
		s.Errorf("bdd: attachment add: %v\n", err)
		return ExitCode(err)
	}

	if s.JSON {
		if err := NewJSONEncoder(s.Stdout).Object(toAttachmentResult(*a)); err != nil {
			s.Errorf("bdd: attachment add: %v\n", err)
			return ExitOther
		}
		return ExitSuccess
	}
	fmt.Fprintln(s.Stdout, a.UUID)
	return ExitSuccess
}

// runAttachmentSave implements `bdd attachment save <uuid> <path>`.
func runAttachmentSave(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) < 2 {
		s.Errorf("bdd: attachment save: uuid and path are required\n")
		return ExitUsage
	}
	uuidStr, path := args[0], args[1]
	if len(args) > 2 {
		s.Errorf("bdd: attachment save: unexpected argument %q\n", args[2])
		return ExitUsage
	}

	if info, err := os.Stat(path); err == nil && info.IsDir() {
		s.Errorf("bdd: attachment save: %s is a directory\n", path)
		return ExitUsage
	}

	ctx := context.Background()
	db, code := openDB(ctx, g, "attachment save", s)
	if db == nil {
		return code
	}
	defer db.Close()

	data, err := db.AttachmentData(ctx, uuidStr)
	if err != nil {
		s.Errorf("bdd: attachment save: %v\n", err)
		return ExitCode(err)
	}

	if err := writeFileAtomically(path, data); err != nil {
		s.Errorf("bdd: attachment save: %v\n", err)
		return ExitOther
	}

	if s.JSON {
		if err := NewJSONEncoder(s.Stdout).Object(struct {
			UUID string `json:"uuid"`
			Path string `json:"path"`
			Size int64  `json:"size"`
		}{UUID: uuidStr, Path: path, Size: int64(len(data))}); err != nil {
			s.Errorf("bdd: attachment save: %v\n", err)
			return ExitOther
		}
		return ExitSuccess
	}
	if s.Silent {
		fmt.Fprintln(s.Stdout, path)
		return ExitSuccess
	}
	fmt.Fprintf(s.Stdout, "saved %s to %s\n", uuidStr, path)
	return ExitSuccess
}

// writeFileAtomically writes data to path by writing a temp file beside the
// destination and renaming it into place, so an interrupted save never
// leaves a half-written file where a complete one used to be.
func writeFileAtomically(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".attachment-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// runAttachmentShow implements `bdd attachment show <uuid>` and
// `bdd attachment show <uuid> --data`.
func runAttachmentShow(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) != 1 {
		s.Errorf("bdd: attachment show: expected exactly one uuid argument\n")
		return ExitUsage
	}
	uuidStr := args[0]

	dataMode := flagBool(cmd.Flags(), "data")
	if dataMode && s.JSON {
		s.Errorf("bdd: attachment show: --data cannot be combined with --json\n")
		return ExitUsage
	}

	ctx := context.Background()
	db, code := openDB(ctx, g, "attachment show", s)
	if db == nil {
		return code
	}
	defer db.Close()

	if dataMode {
		data, err := db.AttachmentData(ctx, uuidStr)
		if err != nil {
			s.Errorf("bdd: attachment show: %v\n", err)
			return ExitCode(err)
		}
		// The user explicitly asked for the raw blob via --data, and is
		// expected to redirect stdout (e.g. to a file or a pipe); writing
		// it straight through, unlike every other human output path in
		// this command group, is safe here precisely because it bypasses
		// sanitizeForTerminal, which would corrupt binary bytes.
		if _, err := s.Stdout.Write(data); err != nil {
			s.Errorf("bdd: attachment show: %v\n", err)
			return ExitOther
		}
		return ExitSuccess
	}

	a, err := db.Attachment(ctx, uuidStr)
	if err != nil {
		s.Errorf("bdd: attachment show: %v\n", err)
		return ExitCode(err)
	}

	result := toAttachmentResult(*a)
	if s.JSON {
		if err := NewJSONEncoder(s.Stdout).Object(result); err != nil {
			s.Errorf("bdd: attachment show: %v\n", err)
			return ExitOther
		}
		return ExitSuccess
	}
	fmt.Fprintf(s.Stdout, "uuid:       %s\n", result.UUID)
	fmt.Fprintf(s.Stdout, "card_id:    %s\n", result.CardID)
	fmt.Fprintf(s.Stdout, "filename:   %s\n", sanitizeForTerminal(result.Filename))
	fmt.Fprintf(s.Stdout, "mime_type:  %s\n", sanitizeForTerminal(result.MimeType))
	fmt.Fprintf(s.Stdout, "size:       %s\n", formatAttachmentSize(result.Size))
	fmt.Fprintf(s.Stdout, "created_at: %s\n", result.CreatedAt)
	return ExitSuccess
}

// runAttachmentRemove implements `bdd attachment remove <uuid>`.
func runAttachmentRemove(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) != 1 {
		s.Errorf("bdd: attachment remove: expected exactly one uuid argument\n")
		return ExitUsage
	}
	uuidStr := args[0]

	ctx := context.Background()
	db, code := openDB(ctx, g, "attachment remove", s)
	if db == nil {
		return code
	}
	defer db.Close()

	if err := db.RemoveAttachment(ctx, uuidStr); err != nil {
		s.Errorf("bdd: attachment remove: %v\n", err)
		return ExitCode(err)
	}

	if s.JSON {
		if err := NewJSONEncoder(s.Stdout).Object(struct {
			UUID string `json:"uuid"`
		}{UUID: uuidStr}); err != nil {
			s.Errorf("bdd: attachment remove: %v\n", err)
			return ExitOther
		}
		return ExitSuccess
	}
	fmt.Fprintln(s.Stdout, uuidStr)
	return ExitSuccess
}
