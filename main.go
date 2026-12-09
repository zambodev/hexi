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

type State int

const (
	NormalState State = iota
	CommandState
	SearchState
	ErrorState
)

func ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func WriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0644)
}

func ToAscii(bytes []byte) string {
	out := make([]byte, len(bytes))
	for idx, b := range bytes {
		if b >= 32 && b <= 127 {
			out[idx] = b
		} else {
			out[idx] = '.'
		}
	}

	return string(out)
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

func PrintChunk(data []byte, offset int, indexs []int, len int, state State, cmdBuff []byte) error {
	_, maxLines, err := GetTermSize()
	if err != nil {
		return err
	}

	termHeight := maxLines
	if state != NormalState {
		maxLines--
	}

	fmt.Print("\x1b[2J\x1b[H")

	colorOffset := offset
	colorFound := false
	colorLen := 0
	addr := offset

	for chunk := range slices.Chunk(data[offset:], 16) {
		if maxLines <= 0 {
			break
		}

		fmt.Printf("%08x    ", addr)
		for idx, sub := range chunk {
			if slices.Contains(indexs, colorOffset) {
				fmt.Printf("\x1b[31m")
				colorFound = true
				colorLen = len
			}

			if colorFound && colorLen == 0 {
				fmt.Printf("\x1b[39m")
			}

			if idx > 0 && idx%4 == 0 {
				fmt.Printf(" ")
			}
			fmt.Printf("%02x", sub)

			if colorLen > 0 {
				colorLen--
			}
			colorOffset++
		}
		fmt.Printf("    %s\r", ToAscii(chunk))

		if maxLines > 1 {
			fmt.Printf("\n")
		}

		maxLines--
		addr += 16
	}

	if state != NormalState {
		if state == ErrorState {
			fmt.Printf("\x1b[%d;1H\x1b[31m! %s\x1b[39m", termHeight, cmdBuff)
		} else {
			fmt.Printf("\x1b[%d;1H%s", termHeight, cmdBuff)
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

	state := NormalState
	buff := make([]byte, 3)
	offset := 0
	keywordLen := 0
	cmdBuff := make([]byte, 128)
	indexs := []int{}

	for {
		if err := PrintChunk(data, offset, indexs, keywordLen, state, cmdBuff); err != nil {
			log.Fatal(err)
		}

		n, err := os.Stdin.Read(buff)
		if err != nil {
			log.Fatal(err)
		}

		if state == ErrorState {
			// Any keypress dismisses the error
			clear(cmdBuff)
			state = NormalState
			fmt.Print("\x1b[?25l")
		} else if n == 1 && state == NormalState && buff[0] == 'q' {
			break
		} else if n == 1 && state == NormalState && buff[0] == 'k' {
			if offset < len(data)-1 {
				offset += 16
			}
		} else if n == 1 && state == NormalState && buff[0] == 'j' {
			offset -= 16
			if offset < 0 {
				offset = 0
			}
		} else if n == 1 && state == NormalState && buff[0] == ':' {
			state = CommandState
			cmdBuff = append(cmdBuff, ": "...)
			fmt.Print("\x1b[?25h")
		} else if n == 1 && state == NormalState && buff[0] == '/' {
			state = SearchState
			cmdBuff = append(cmdBuff, "/ "...)
			fmt.Print("\x1b[?25h")
		} else if state == CommandState && buff[0] == 27 {
			// ESC
			clear(cmdBuff)
			state = NormalState
			fmt.Print("\x1b[?25l")
		} else if state == SearchState && buff[0] == 27 {
			// ESC
			clear(cmdBuff)
			state = NormalState
			fmt.Print("\x1b[?25l")
		} else if state == CommandState && buff[0] == 13 {
			// CR
			err := Execute(cmdBuff, data, path)
			clear(cmdBuff)
			if err != nil {
				cmdBuff = append(cmdBuff, err.Error()...)
				state = ErrorState
			} else {
				state = NormalState
			}
			fmt.Print("\x1b[?25l")
		} else if state == SearchState && buff[0] == 13 {
			// CR
			indexs = Search(data, cmdBuff)
			keywordLen = len(cmdBuff)
			clear(cmdBuff)
			fmt.Print("\x1b[?25l")
		} else if state != NormalState {
			cmdBuff = append(cmdBuff, buff[0])
		}
	}
}
