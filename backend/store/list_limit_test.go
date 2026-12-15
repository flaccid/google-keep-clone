package store

import (
	"testing"

	"github.com/flaccid/google-keep-clone/backend/gen/notes"
)

func TestValidateConstraintsCountsNestedListItems(t *testing.T) {
	items := func(n int) []*notes.ListItem {
		out := make([]*notes.ListItem, n)
		for i := range out {
			out[i] = &notes.ListItem{}
		}
		return out
	}
	if err := validateConstraints(nil, "", items(MaxListItems)); err != nil {
		t.Fatalf("%d root items: %v", MaxListItems, err)
	}
	if err := validateConstraints(nil, "", items(MaxListItems+1)); err == nil {
		t.Fatalf("%d root items accepted", MaxListItems+1)
	}
	nested := items(500)
	nested[0].ChildListItems = items(500)
	if err := validateConstraints(nil, "", nested); err != nil {
		t.Fatalf("1000 items with children: %v", err)
	}
	nested[1].ChildListItems = items(1)
	if err := validateConstraints(nil, "", nested); err == nil {
		t.Fatal("1001 items with children accepted")
	}
}
