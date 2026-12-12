// Package formatting validates and stores rich text formatting of a note
// body's text (an extension to the Google Keep API). Line styles name
// heading lines; text styles mark bold, italic, underline and strikethrough ranges in
// UTF-16 code units, as JavaScript strings count them.
package formatting

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf16"

	"github.com/flaccid/google-keep-clone/backend/gen/notes"
)

// MaxTextStyles bounds the number of character style ranges in one body.
const MaxTextStyles = 10000

var styles = map[string]bool{"HEADING_1": true, "HEADING_2": true, "HEADING_3": true}

// Length returns the length of text in UTF-16 code units.
func Length(text string) int { return len(utf16.Encode([]rune(text))) }

// Validate reports whether f is a valid formatting of text: line styles in
// increasing order on existing lines; text styles non-empty, inside the text,
// sorted, not overlapping and each setting at least one style.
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
		if t == nil || t.Start < end || t.End <= t.Start || t.End > length || !(on(t.Bold) || on(t.Italic) || on(t.Underline) || on(t.Strikethrough)) {
			return errors.New("invalid text style")
		}
		end = t.End
	}
	return nil
}

// Normalize returns nil for formatting that formats nothing.
func Normalize(f *notes.TextFormatting) *notes.TextFormatting {
	if f == nil || (len(f.LineStyles) == 0 && len(f.TextStyles) == 0) {
		return nil
	}
	return f
}

func on(b *bool) bool { return b != nil && *b }

type stored struct {
	LineStyles []*notes.LineStyle `json:"lineStyles,omitempty"`
	TextStyles []*textStyle       `json:"textStyles,omitempty"`
}

type textStyle struct {
	Start         int  `json:"start"`
	End           int  `json:"end"`
	Bold          bool `json:"bold,omitempty"`
	Italic        bool `json:"italic,omitempty"`
	Underline     bool `json:"underline,omitempty"`
	Strikethrough bool `json:"strikethrough,omitempty"`
}

// Marshal encodes formatting for a JSON database column; nil for none.
func Marshal(f *notes.TextFormatting) ([]byte, error) {
	f = Normalize(f)
	if f == nil {
		return nil, nil
	}
	s := stored{LineStyles: f.LineStyles}
	for _, t := range f.TextStyles {
		s.TextStyles = append(s.TextStyles, &textStyle{Start: t.Start, End: t.End, Bold: on(t.Bold), Italic: on(t.Italic), Underline: on(t.Underline), Strikethrough: on(t.Strikethrough)})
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
	for _, t := range s.TextStyles {
		f.TextStyles = append(f.TextStyles, &notes.TextStyle{Start: t.Start, End: t.End, Bold: flag(t.Bold), Italic: flag(t.Italic), Underline: flag(t.Underline), Strikethrough: flag(t.Strikethrough)})
	}
	return Normalize(f), nil
}

func flag(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}
