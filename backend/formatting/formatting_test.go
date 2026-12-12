package formatting

import (
	"testing"

	"github.com/flaccid/google-keep-clone/backend/gen/notes"
)

func yes() *bool { b := true; return &b }

func TestValidate(t *testing.T) {
	text := "Title\nbody 😀 text"
	valid := &notes.TextFormatting{
		LineStyles: []*notes.LineStyle{{Line: 0, Style: "HEADING_1"}, {Line: 1, Style: "HEADING_3"}},
		TextStyles: []*notes.TextStyle{{Start: 0, End: 5, Bold: yes()}, {Start: 11, End: 13, Italic: yes(), Underline: yes()}, {Start: 13, End: Length(text), Bold: yes()}},
	}
	if err := Validate(text, valid); err != nil {
		t.Fatal(err)
	}
	if Length("😀") != 2 {
		t.Fatal("offsets must count UTF-16 code units")
	}
	for name, f := range map[string]*notes.TextFormatting{
		"line out of range":   {LineStyles: []*notes.LineStyle{{Line: 2, Style: "HEADING_1"}}},
		"line order":          {LineStyles: []*notes.LineStyle{{Line: 1, Style: "HEADING_1"}, {Line: 0, Style: "HEADING_2"}}},
		"two styles one line": {LineStyles: []*notes.LineStyle{{Line: 0, Style: "HEADING_1"}, {Line: 0, Style: "HEADING_2"}}},
		"unknown style":       {LineStyles: []*notes.LineStyle{{Line: 0, Style: "HEADING_4"}}},
		"empty range":         {TextStyles: []*notes.TextStyle{{Start: 3, End: 3, Bold: yes()}}},
		"past the end":        {TextStyles: []*notes.TextStyle{{Start: 0, End: Length(text) + 1, Bold: yes()}}},
		"overlap":             {TextStyles: []*notes.TextStyle{{Start: 0, End: 4, Bold: yes()}, {Start: 3, End: 6, Italic: yes()}}},
		"no style":            {TextStyles: []*notes.TextStyle{{Start: 0, End: 4}}},
	} {
		if Validate(text, f) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	if data, _ := Marshal(&notes.TextFormatting{}); data != nil {
		t.Fatal("empty formatting is stored as none")
	}
	in := &notes.TextFormatting{LineStyles: []*notes.LineStyle{{Line: 0, Style: "HEADING_2"}}, TextStyles: []*notes.TextStyle{{Start: 1, End: 3, Underline: yes()}, {Start: 3, End: 4, Strikethrough: yes()}}}
	data, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Unmarshal(data)
	if err != nil || out.LineStyles[0].Style != "HEADING_2" || out.TextStyles[0].End != 3 || out.TextStyles[0].Bold != nil || !*out.TextStyles[0].Underline || len(out.TextStyles) != 2 || !*out.TextStyles[1].Strikethrough || out.TextStyles[1].Underline != nil {
		t.Fatalf("round trip = %+v %v", out, err)
	}
	if out, _ := Unmarshal(nil); out != nil {
		t.Fatal("no column value means no formatting")
	}
}
