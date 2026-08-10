package cli

import (
	"context"

	"github.com/spf13/cobra"
)

// runCardShow implements `bdd show <id>`.
func runCardShow(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) != 1 {
		s.Errorf("bdd: show: expected exactly one card id argument\n")
		return ExitUsage
	}
	id := args[0]

	ctx := context.Background()
	db, code := openDB(ctx, g, "show", s)
	if db == nil {
		return code
	}
	defer db.Close()

	card, err := db.GetCard(ctx, id)
	if err != nil {
		s.Errorf("bdd: show: %v\n", err)
		return ExitCode(err)
	}

	notes, err := db.Notes(ctx, id)
	if err != nil {
		s.Errorf("bdd: show: %v\n", err)
		return ExitCode(err)
	}

	attachments, err := db.Attachments(ctx, id)
	if err != nil {
		s.Errorf("bdd: show: %v\n", err)
		return ExitCode(err)
	}

	result := ShowResult{CardResult: toCardResult(card), Notes: toNoteResults(notes), Attachments: toAttachmentResults(attachments)}
	return emitShow(s, result, workspaceDir(db.Path()))
}
