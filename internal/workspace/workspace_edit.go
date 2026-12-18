package workspace

import (
	"context"
	"errors"
	"slices"
	"strings"
)

type FileEdits struct {
	Path  string
	Edits []TextEdit
}

func ApplyTextEdits(text string, edits []TextEdit) (string, error) {
	type span struct {
		begin, end int
		text       string
	}
	index := IndexText(text)
	spans := make([]span, 0, len(edits))
	for _, edit := range edits {
		begin, end := index.Offset(edit.Start), index.Offset(edit.End)
		if begin > end || index.Position(begin) != edit.Start || index.Position(end) != edit.End {
			return "", ErrChanged
		}
		spans = append(spans, span{begin, end, edit.Text})
	}
	slices.SortStableFunc(spans, func(a, b span) int { return a.begin - b.begin })
	var output strings.Builder
	last := 0
	for _, edit := range spans {
		if edit.begin < last {
			return "", ErrChanged
		}
		output.WriteString(text[last:edit.begin])
		output.WriteString(edit.text)
		last = edit.end
	}
	output.WriteString(text[last:])
	return output.String(), nil
}

type DocumentChange struct {
	Before *Document
	// Text is nil for a document whose baseline needs validation.
	Text *string
}

// ChangeDocuments preflights every baseline, then publishes each staged file
// with the normal document writer. A failed or cancelled write rolls back the
// files already published. A concurrent external edit wins over rollback.
func (f *Folder) ChangeDocuments(ctx context.Context, changes []DocumentChange) (map[string]*Document, error) {
	type change struct {
		old               *Document
		text, raw, source string
	}
	var writes []change
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	for _, item := range changes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d := item.Before
		if d.project != f.project {
			return nil, ErrChanged
		}
		current, err := d.ReadEditorCurrent()
		if err != nil || !d.SameDiskVersion(current) {
			return nil, ErrChanged
		}
		if item.Text != nil && *item.Text != d.Text {
			raw, source, err := d.encoded(*item.Text)
			if err != nil {
				return nil, err
			}
			writes = append(writes, change{old: d, text: *item.Text, raw: raw, source: source})
		}
	}
	applied := make(map[string]*Document, len(writes))
	rollback := func(cause error) error {
		for _, item := range slices.Backward(writes) {
			next := applied[item.old.Path]
			if next == nil {
				continue
			}
			if _, err := next.saveLocked(item.old.Text, item.old.raw, item.old.sourceText); err != nil {
				copy, copyErr := item.old.SaveCopy(item.old.Text)
				if copy != nil {
					err = errors.Join(err, errors.New(copy.Path))
				}
				cause = errors.Join(cause, err, copyErr)
			}
		}
		return cause
	}
	for _, item := range writes {
		if err := ctx.Err(); err != nil {
			return nil, rollback(err)
		}
		next, err := item.old.saveLocked(item.text, item.raw, item.source)
		if err != nil {
			return nil, rollback(err)
		}
		applied[next.Path] = next
	}
	return applied, nil
}
