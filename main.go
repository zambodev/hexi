package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/term"
)

func ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func WriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0644)
}

func GetTermSize() (int, int, error) {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		return 0, 0, fmt.Errorf("stdout is not a terminal")
	}

	width, height, err := term.GetSize(fd)
	if err != nil {
		return 0, 0, err
	}

	return width, height, nil
}

func PrintChunk(e *Editor) error {
	_, maxLines, err := GetTermSize()
	if err != nil {
		return err
	}

	termHeight := maxLines
	if e.state != NormalState {
		maxLines--
	}

	fmt.Print("\x1b[2J\x1b[H")

	colorOffset := e.offset
	addr := e.offset

	for chunk := range slices.Chunk(e.data[e.offset:], 16) {
		if maxLines <= 0 {
			break
		}

		fmt.Printf("%08x    ", addr)
		red := false
		for idx, sub := range chunk {
			if InMatch(e.indexs, e.keywordLen, colorOffset) {
				if !red {
					fmt.Printf("\x1b[31m")
					red = true
				}
			} else if red {
				fmt.Printf("\x1b[39m")
				red = false
			}

			if idx > 0 && idx%4 == 0 {
				fmt.Printf(" ")
			}
			fmt.Printf("%02x", sub)

			colorOffset++
		}
		if red {
			fmt.Printf("\x1b[39m")
		}
		fmt.Printf("    ")
		ared := false
		for idx, sub := range chunk {
			if InMatch(e.indexs, e.keywordLen, addr+idx) {
				if !ared {
					fmt.Printf("\x1b[31m")
					ared = true
				}
			} else if ared {
				fmt.Printf("\x1b[39m")
				ared = false
			}

			if sub >= 32 && sub <= 127 {
				fmt.Printf("%c", sub)
			} else {
				fmt.Printf(".")
			}
		}
		if ared {
			fmt.Printf("\x1b[39m")
		}
		fmt.Printf("\r")

		if maxLines > 1 {
			fmt.Printf("\n")
		}

		maxLines--
		addr += 16
	}

	if e.state != NormalState {
		if e.state == ErrorState {
			fmt.Printf("\x1b[%d;1H\x1b[31m! %s\x1b[39m", termHeight, e.cmdBuff)
		} else {
			fmt.Printf("\x1b[%d;1H%s", termHeight, e.cmdBuff)
			// reposition the cursor if it sits inside the buffer
			if e.cursor < len(e.cmdBuff) {
				fmt.Printf("\x1b[%dD", len(e.cmdBuff)-e.cursor)
			}
		}
	}

	return nil
}

func Execute(cmdBuff []byte, data []byte, path string) error {
	cmd := strings.Fields(string(cmdBuff))
	if len(cmd) < 2 {
		return fmt.Errorf("no command")
	}

	switch cmd[1] {
	case "write":
		if len(cmd) < 5 {
			return fmt.Errorf("usage: write <addr> <value> <size> in hex")
		}

		address, err := strconv.ParseInt(cmd[2], 16, 64)
		if err != nil {
			return fmt.Errorf("invalid address: %w", err)
		}
		value, err := strconv.ParseInt(cmd[3], 16, 64)
		if err != nil {
			return fmt.Errorf("invalid value: %w", err)
		}
		size, err := strconv.ParseInt(cmd[4], 16, 64)
		if err != nil {
			return fmt.Errorf("invalid size: %w", err)
		}
		if address < 0 || size < 0 || address+size > int64(len(data)) {
			return fmt.Errorf("write out of bounds")
		}

		buff := make([]byte, 8)
		binary.LittleEndian.PutUint64(buff, uint64(value))

		for i := range size {
			data[address+i] = buff[i]
		}
	case "save":
		return WriteFile(path, data)
	default:
		return fmt.Errorf("unknown command: %s", cmd[1])
	}

	return nil
}

func InMatch(indexs []int, length int, pos int) bool {
	for _, s := range indexs {
		if pos < s {
			break
		}
		if pos < s+length {
			return true
		}
	}

	return false
}

func Search(data []byte, keyword []byte) []int {
	var indexs []int
	offset := 0

	for {
		if offset >= len(data) {
			break
		}

		idx := bytes.Index(data[offset:], keyword)
		if idx == -1 {
			break
		}

		indexs = append(indexs, offset+idx)
		offset += idx + len(keyword)
	}

	return indexs
}

func main() {
	path := os.Args[1]
	data, err := ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}

	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		log.Fatal("stdin is not a terminal")
	}

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		log.Fatal(err)
	}
	defer term.Restore(fd, oldState)

	// Hide cursor
	fmt.Print("\x1b[?25l")
	// Always show cursor again before exiting
	defer fmt.Print("\x1b[?25h")

	e := newEditor(path, data)
	buff := make([]byte, 8) // room for escape sequences (Delete is ESC [ 3 ~, 4 bytes)

	for !e.quitting {
		if err := PrintChunk(e); err != nil {
			log.Fatal(err)
		}

		n, err := os.Stdin.Read(buff)
		if err != nil {
			log.Fatal(err)
		}

		// stdin can deliver several bytes at once; decode and dispatch each key
		for _, k := range decodeKeys(buff, n) {
			// Any keypress dismisses the error
			if e.state == ErrorState {
				e.dismissError()
				continue
			}

			if fn, ok := e.keys[e.state][k]; ok {
				fn()
				if e.quitting {
					break
				}
				continue
			}

			// unmapped byte: insert at the cursor in Command/Search states
			if (e.state == CommandState || e.state == SearchState) && k < 128 {
				e.insert(k)
			}
		}
	}
}