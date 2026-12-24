// Package formatting validates and stores rich text formatting of a note
// body's text (an extension to the Google Keep API). Line styles name
// headings and list items; text styles mark bold, italic, underline and strikethrough ranges in
// UTF-16 code units, as JavaScript strings count them; embeds show attachments
// inline at U+FFFC placeholder characters.
package formatting

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf16"

	"github.com/flaccid/google-keep-clone/backend/gen/notes"
)

// Placeholder is the character that holds an embed's place in the text.
const Placeholder = '\uFFFC'

// MaxTextStyles bounds the number of character style ranges in one body.
const MaxTextStyles = 10000

var styles = map[string]bool{
	"HEADING_1": true, "HEADING_2": true, "HEADING_3": true,
	"BULLETED_LIST_ITEM": true, "NUMBERED_LIST_ITEM": true,
}

// Length returns the length of text in UTF-16 code units.
func Length(text string) int { return len(utf16.Encode([]rune(text))) }

// Validate reports whether f is a valid formatting of text: line styles in
// increasing order on existing lines; text styles non-empty, inside the text,
// sorted, not overlapping and each setting at least one style; embeds in
// increasing order, each on a placeholder and naming a distinct attachment.
// A placeholder without an embed is allowed (a client that does not know
// embeds may drop them); whether the attachments belong to the note is the
// caller's check (see Attachments).
func Validate(text string, f *notes.TextFormatting) error {
	if f == nil {
		return nil
	}
	lines := strings.Count(text, "\n") + 1
	previous := -1
	for _, l := range f.LineStyles {
		if l == nil || l.Line <= previous || l.Line >= lines || !styles[l.Style] {
			return errors.New("invalid line style")
		}
		previous = l.Line
	}
	if len(f.TextStyles) > MaxTextStyles {
		return errors.New("too many text styles")
	}
	length, end := Length(text), 0
	for _, t := range f.TextStyles {
		if t == nil || t.Start < end || t.End <= t.Start || t.End > length || !(on(t.Bold) || on(t.Italic) || on(t.Underline) || on(t.Strikethrough) || on(t.NoLink)) {
			return errors.New("invalid text style")
		}
		end = t.End
	}
	units, previous, seen := utf16.Encode([]rune(text)), -1, map[string]bool{}
	for _, e := range f.Embeds {
		if e == nil || e.Offset <= previous || e.Offset >= len(units) || units[e.Offset] != Placeholder || e.Attachment == "" || seen[e.Attachment] {
			return errors.New("invalid embed")
		}
		previous, seen[e.Attachment] = e.Offset, true
	}
	return nil
}

// Attachments returns the IDs of the attachments f embeds.
func Attachments(f *notes.TextFormatting) []string {
	var ids []string
	if f != nil {
		for _, e := range f.Embeds {
			ids = append(ids, e.Attachment)
		}
	}
	return ids
}

// DropAttachment removes the embed of an attachment and its placeholder from
// text, shifting later offsets; text and f are returned unchanged if the
// attachment is not embedded. Use it when the attachment is deleted.
func DropAttachment(text string, f *notes.TextFormatting, attachment string) (string, *notes.TextFormatting) {
	if f == nil {
		return text, nil
	}
	at := -1
	for _, e := range f.Embeds {
		if e.Attachment == attachment {
			at = e.Offset
		}
	}
	units := utf16.Encode([]rune(text))
	if at < 0 || at >= len(units) || units[at] != Placeholder {
		return text, f
	}
	shift := func(o int) int {
		if o > at {
			return o - 1
		}
		return o
	}
	out := &notes.TextFormatting{LineStyles: f.LineStyles}
	for _, t := range f.TextStyles {
		if start, end := shift(t.Start), shift(t.End); end > start {
			c := *t
			c.Start, c.End = start, end
			out.TextStyles = append(out.TextStyles, &c)
		}
	}
	for _, e := range f.Embeds {
		if e.Offset != at {
			out.Embeds = append(out.Embeds, &notes.Embed{Offset: shift(e.Offset), Attachment: e.Attachment})
		}
	}
	return string(utf16.Decode(append(units[:at:at], units[at+1:]...))), Normalize(out)
}

// Normalize returns nil for formatting that formats nothing.
func Normalize(f *notes.TextFormatting) *notes.TextFormatting {
	if f == nil || (len(f.LineStyles) == 0 && len(f.TextStyles) == 0 && len(f.Embeds) == 0) {
		return nil
	}
	return f
}

func on(b *bool) bool { return b != nil && *b }

type stored struct {
	LineStyles []*notes.LineStyle `json:"lineStyles,omitempty"`
	TextStyles []*textStyle       `json:"textStyles,omitempty"`
	Embeds     []*embed           `json:"embeds,omitempty"`
}

type embed struct {
	Offset     int    `json:"offset"`
	Attachment string `json:"attachment"`
}

type textStyle struct {
	Start         int  `json:"start"`
	End           int  `json:"end"`
	Bold          bool `json:"bold,omitempty"`
	Italic        bool `json:"italic,omitempty"`
	Underline     bool `json:"underline,omitempty"`
	Strikethrough bool `json:"strikethrough,omitempty"`
	NoLink        bool `json:"noLink,omitempty"`
}

// Marshal encodes formatting for a JSON database column; nil for none.
func Marshal(f *notes.TextFormatting) ([]byte, error) {
	f = Normalize(f)
	if f == nil {
		return nil, nil
	}
	s := stored{LineStyles: f.LineStyles}
	for _, e := range f.Embeds {
		s.Embeds = append(s.Embeds, &embed{Offset: e.Offset, Attachment: e.Attachment})
	}
	for _, t := range f.TextStyles {
		s.TextStyles = append(s.TextStyles, &textStyle{Start: t.Start, End: t.End, Bold: on(t.Bold), Italic: on(t.Italic), Underline: on(t.Underline), Strikethrough: on(t.Strikethrough), NoLink: on(t.NoLink)})
	}
	return json.Marshal(s)
}

// Unmarshal decodes a JSON database column written by Marshal; nil for none.
func Unmarshal(data []byte) (*notes.TextFormatting, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var s stored
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	f := &notes.TextFormatting{LineStyles: s.LineStyles}
	for _, e := range s.Embeds {
		f.Embeds = append(f.Embeds, &notes.Embed{Offset: e.Offset, Attachment: e.Attachment})
	}
	for _, t := range s.TextStyles {
		f.TextStyles = append(f.TextStyles, &notes.TextStyle{Start: t.Start, End: t.End, Bold: flag(t.Bold), Italic: flag(t.Italic), Underline: flag(t.Underline), Strikethrough: flag(t.Strikethrough), NoLink: flag(t.NoLink)})
	}
	return Normalize(f), nil
}

func flag(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}
