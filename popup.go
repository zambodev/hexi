package main

import (
	"fmt"
	"strings"
)

// DrawPopup renders lines in a centered bordered box, clearing the screen
// first (\x1b[2J\x1b[H, like PrintChunk). Pure renderer — no editor state — so
// any popup content can reuse it. Lines longer than the terminal are truncated
// (no wrapping; narrow terminals clip instead of reflowing).
func DrawPopup(lines []string) error {
	width, height, err := GetTermSize()
	if err != nil {
		return err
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

	hline := "+" + strings.Repeat("-", boxW) + "+"
	avail := max(0, width-left) // room from the left border to the screen edge

	fmt.Printf("\x1b[%d;%dH%s", top, left, hline)
	for i, l := range lines {
		if len(l) > avail {
			l = l[:avail]
		}
		fmt.Printf("\x1b[%d;%dH|%s|\n", top+1+i, left, l)
	}
	fmt.Printf("\x1b[%d;%dH%s", top+boxH-1, left, hline)

	return nil
}
