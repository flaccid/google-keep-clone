package store

import (
	"context"
	"testing"

	notes "github.com/flaccid/google-keep-clone/backend/gen/notes"
)

func TestNoteBodyFormatting(t *testing.T) {
	pool := newTestPool(t)
	s := NewNoteStore(pool, nil)
	ctx := context.Background()
	text, list := "text", "list"
	bold := true
	f := &notes.TextFormatting{LineStyles: []*notes.LineStyle{{Line: 0, Style: "HEADING_3"}}, TextStyles: []*notes.TextStyle{{Start: 0, End: 2, Bold: &bold}}}
	formatted := func(n *notes.Note) *notes.TextFormatting { return n.Body.Text.Formatting }

	if _, err := s.CreateFormatted(ctx, testOwner, "t", &text, "Hi\nthere", &notes.TextFormatting{LineStyles: []*notes.LineStyle{{Line: 5, Style: "HEADING_1"}}}, "DEFAULT", false, false, nil, nil); err == nil {
		t.Fatal("invalid formatting accepted")
	}
	n, err := s.CreateFormatted(ctx, testOwner, "t", &text, "Hi\nthere", f, "DEFAULT", false, false, nil, nil)
	if err != nil || formatted(n) == nil || formatted(n).LineStyles[0].Style != "HEADING_3" || !*formatted(n).TextStyles[0].Bold {
		t.Fatalf("create = %+v %v", n, err)
	}
	id, err := parseNoteName(*n.Name)
	if err != nil {
		t.Fatal(err)
	}
	same := "Hi\nthere"
	if n, err = s.Update(ctx, testOwner, id, nil, &text, &same, nil, nil, nil, nil, nil); err != nil || formatted(n) == nil {
		t.Fatalf("unchanged text without formatting must keep it: %+v %v", n, err)
	}
	changed := "Hello\nthere"
	if n, err = s.Update(ctx, testOwner, id, nil, &text, &changed, nil, nil, nil, nil, nil); err != nil || formatted(n) != nil {
		t.Fatalf("changed text without formatting must drop it: %+v %v", n, err)
	}
	if n, err = s.UpdateFormatted(ctx, testOwner, id, nil, &text, &changed, f, nil, nil, nil, nil, nil); err != nil || formatted(n) == nil {
		t.Fatalf("set formatting: %+v %v", n, err)
	}
	if n, err = s.UpdateFormatted(ctx, testOwner, id, nil, &text, &changed, &notes.TextFormatting{}, nil, nil, nil, nil, nil); err != nil || formatted(n) != nil {
		t.Fatalf("empty formatting must clear it on unchanged text: %+v %v", n, err)
	}
	if n, err = s.UpdateFormatted(ctx, testOwner, id, nil, &text, &changed, f, nil, nil, nil, nil, nil); err != nil || formatted(n) == nil {
		t.Fatalf("set formatting again: %+v %v", n, err)
	}
	empty := ""
	if n, err = s.Update(ctx, testOwner, id, nil, &list, &empty, nil, nil, nil, nil, []*notes.ListItem{}); err != nil || n.Body.List == nil {
		t.Fatalf("to list: %+v %v", n, err)
	}
	if n, err = s.Update(ctx, testOwner, id, nil, &text, &changed, nil, nil, nil, nil, nil); err != nil || formatted(n) != nil {
		t.Fatalf("a list body carries no formatting: %+v %v", n, err)
	}
}
