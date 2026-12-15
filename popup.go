package main

import (
	"fmt"
	"strings"
)

// DrawPopup renders lines in a centered bordered box, clearing the screen
// first (\x1b[2J\x1b[H, like PrintChunk). Pure renderer — no editor state — so
// any popup content can reuse it. Everything is clipped to the terminal:
// longer lines are truncated (no wrapping; narrow terminals clip instead of
// reflowing), and more lines than fit between the borders are dropped in favor
// of a ".. N more" indicator, so nothing is ever drawn off-screen.
func DrawPopup(lines []string) error {
	width, height, err := GetTermSize()
	if err != nil {
		return err
	}

	// Clip to screen height: at most height-2 rows fit between the borders.
	// Keep one row back for an indicator when there's room, otherwise clip
	// silently (degenerate terminals too small even for that).
	maxRows := max(0, height-2)
	if dropped := len(lines) - maxRows; dropped > 1 && maxRows >= 1 {
		// full slice expression caps the result so append can't scribble over a
		// caller-shared backing array — it reallocates instead
		lines = append(lines[:maxRows-1:maxRows], fmt.Sprintf(".. %d more", dropped))
	} else if dropped > 0 {
		lines = lines[:maxRows]
	}

	boxW := 0 // inner content width = longest line
	for _, l := range lines {
		if len(l) > boxW {
			boxW = len(l)
		}
	}
	boxH := len(lines) + 2 // border rows top and bottom

	top := max(1, (height-boxH)/2+1)
	left := max(1, (width-boxW-2)/2+1)

	fmt.Print("\x1b[2J\x1b[H")

	// Box room from the left column to the screen edge: both borders and every
	// content line are clipped there, so a narrow terminal never wraps.
	room := max(0, width-left+1) // columns usable starting at the box's left border
	inner := max(0, room-2)      // content columns between the two vertical borders
	hline := "+" + strings.Repeat("-", min(boxW, inner)) + "+"
	if len(hline) > room {
		hline = hline[:room]
	}

	fmt.Printf("\x1b[%d;%dH%s", top, left, hline)
	for i, l := range lines {
		if len(l) > inner {
			l = l[:inner]
		}
		fmt.Printf("\x1b[%d;%dH|%s|\n", top+1+i, left, l)
	}
	fmt.Printf("\x1b[%d;%dH%s", top+boxH-1, left, hline)

	return nil
}
