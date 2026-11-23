package main

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func TestRollReqToRollResultRejectsInvalidMax(t *testing.T) {
	for _, in := range []string{"/roll 0", "/roll -1", "/roll", "/roll abc"} {
		if got := rollReqToRollResult(in); got != "" {
			t.Errorf("rollReqToRollResult(%q) = %q, want empty result", in, got)
		}
	}
}

func TestRollReqToRollResultOneSidedDie(t *testing.T) {
	if got, want := rollReqToRollResult("/roll 1"), "roll of 1; result is 1"; got != want {
		t.Errorf("rollReqToRollResult(/roll 1) = %q, want %q", got, want)
	}
}

// TestModalCentersItem pins the geometry all popups share: the item sits in the
// middle of the page at exactly the size it asked for.
func TestModalCentersItem(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("simulation screen: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(100, 30)

	for _, tc := range []struct {
		name          string
		width, height int
		wantX, wantY  int
	}{
		{"list popup", 80, 20, 10, 5},
		{"input popup", 30, 1, 35, 14},
		{"new card form", 100, 26, 0, 2},
	} {
		item := tview.NewBox()
		page := modal(item, tc.width, tc.height)
		page.SetRect(0, 0, 100, 30) // what tview.Pages does with a page
		page.Draw(screen)
		x, y, w, h := item.GetRect()
		if x != tc.wantX || y != tc.wantY || w != tc.width || h != tc.height {
			t.Errorf("%s: got %dx%d at %d,%d, want %dx%d at %d,%d",
				tc.name, w, h, x, y, tc.width, tc.height, tc.wantX, tc.wantY)
		}
	}
}
