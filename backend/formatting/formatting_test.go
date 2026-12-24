package formatting

import (
	"reflect"
	"testing"

	"github.com/flaccid/google-keep-clone/backend/gen/notes"
)

func yes() *bool { b := true; return &b }

func TestUnlinkedURL(t *testing.T) {
	const url = "https://example.org"
	in := &notes.TextFormatting{TextStyles: []*notes.TextStyle{{End: len(url), NoLink: yes()}}}
	if err := Validate(url, in); err != nil {
		t.Fatal(err)
	}
	data, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Unmarshal(data)
	if err != nil || !reflect.DeepEqual(in, out) {
		t.Fatalf("lost noLink: %s (%v)", data, err)
	}
}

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

func TestListItemsRoundTrip(t *testing.T) {
	text := "Trip\n😀\nBook\nPack"
	in := &notes.TextFormatting{
		LineStyles: []*notes.LineStyle{
			{Line: 0, Style: "HEADING_2"},
			{Line: 1, Style: "BULLETED_LIST_ITEM"},
			{Line: 2, Style: "NUMBERED_LIST_ITEM"},
			{Line: 3, Style: "NUMBERED_LIST_ITEM"},
		},
		TextStyles: []*notes.TextStyle{{Start: 8, End: 12, Bold: yes()}},
	}
	if err := Validate(text, in); err != nil {
		t.Fatal(err)
	}
	data, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Unmarshal(data)
	if err != nil || !reflect.DeepEqual(in, out) {
		t.Fatalf("list formatting changed: %s, %v", data, err)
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

func TestEmbeds(t *testing.T) {
	text := "A￼😀\n￼￼"
	e := func(offset int, attachment string) *notes.Embed { return &notes.Embed{Offset: offset, Attachment: attachment} }
	valid := &notes.TextFormatting{Embeds: []*notes.Embed{e(1, "a"), e(5, "b")}}
	if err := Validate(text, valid); err != nil {
		t.Fatalf("a placeholder may lack an embed: %v", err)
	}
	if got := Attachments(valid); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Attachments = %v", got)
	}
	for name, embeds := range map[string][]*notes.Embed{
		"not on a placeholder": {e(0, "a")},
		"past the end":         {e(7, "a")},
		"two on one":           {e(1, "a"), e(1, "b")},
		"order":                {e(5, "a"), e(1, "b")},
		"same attachment":      {e(1, "a"), e(5, "a")},
		"no attachment":        {e(1, "")},
	} {
		if Validate(text, &notes.TextFormatting{Embeds: embeds}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if Normalize(&notes.TextFormatting{Embeds: []*notes.Embed{e(1, "a")}}) == nil {
		t.Fatal("embeds alone are formatting")
	}
	data, err := Marshal(valid)
	if err != nil || string(data) != `{"embeds":[{"offset":1,"attachment":"a"},{"offset":5,"attachment":"b"}]}` {
		t.Fatalf("Marshal = %s %v", data, err)
	}
	if out, err := Unmarshal(data); err != nil || len(out.Embeds) != 2 || out.Embeds[1].Offset != 5 || out.Embeds[1].Attachment != "b" {
		t.Fatalf("Unmarshal = %+v %v", out, err)
	}
}

func TestDropAttachment(t *testing.T) {
	text := "A￼😀\n￼z"
	f := &notes.TextFormatting{
		LineStyles: []*notes.LineStyle{{Line: 1, Style: "HEADING_1"}},
		TextStyles: []*notes.TextStyle{{Start: 1, End: 2, Bold: yes()}, {Start: 2, End: 7, Italic: yes()}},
		Embeds:     []*notes.Embed{{Offset: 1, Attachment: "a"}, {Offset: 5, Attachment: "b"}},
	}
	got, out := DropAttachment(text, f, "a")
	if got != "A😀\n￼z" || len(out.Embeds) != 1 || out.Embeds[0].Offset != 4 || out.Embeds[0].Attachment != "b" ||
		len(out.TextStyles) != 1 || out.TextStyles[0].Start != 1 || out.TextStyles[0].End != 6 || len(out.LineStyles) != 1 {
		t.Fatalf("DropAttachment = %q %+v", got, out)
	}
	if err := Validate(got, out); err != nil {
		t.Fatal(err)
	}
	if f.TextStyles[1].Start != 2 {
		t.Fatal("the input formatting must not change")
	}
	if got, out := DropAttachment(text, f, "c"); got != text || out != f {
		t.Fatal("an attachment that is not embedded changes nothing")
	}
	if got, out := DropAttachment("￼", &notes.TextFormatting{Embeds: []*notes.Embed{{Offset: 0, Attachment: "a"}}}, "a"); got != "" || out != nil {
		t.Fatalf("dropping the only embed leaves no formatting: %q %+v", got, out)
	}
}
