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
)

func ReadFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}

	return data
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

func GetTermSize() (int, int) {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		log.Fatal("stdout is not a terminal")
	}

	width, height, err := term.GetSize(fd)
	if err != nil {
		log.Fatal(err)
	}

	return width, height
}

func PrintChunk(data []byte, offset int, indexs []int, len int, state State, cmdBuff []byte) {
	_, maxLines := GetTermSize()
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
		fmt.Printf("\x1b[%d;1H%s", termHeight, cmdBuff)
	}
}

func Execute(cmdBuff []byte, data []byte, path string) error {
	cmd := strings.Fields(string(cmdBuff))

	switch cmd[1] {
	case "write":
		address, err := strconv.ParseInt(cmd[2], 16, 64)
		if err != nil {
			panic(err)
		}
		value, err := strconv.ParseInt(cmd[3], 16, 64)
		if err != nil {
			panic(err)
		}
		size, err := strconv.ParseInt(cmd[4], 16, 64)
		if err != nil {
			panic(err)
		}

		buff := make([]byte, 8)
		binary.LittleEndian.PutUint64(buff, uint64(value))

		for i := range size {
			data[address+i] = buff[i]
		}
	case "save":
		err := WriteFile(path, data)
		if err != nil {
			panic(err)
		}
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
		offset += offset + idx + len(keyword)
	}

	return indexs
}

func main() {
	path := os.Args[1]
	data := ReadFile(path)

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
		PrintChunk(data, offset, indexs, keywordLen, state, cmdBuff)

		n, err := os.Stdin.Read(buff)
		if err != nil {
			log.Fatal(err)
		}

		if n == 1 && state == NormalState && buff[0] == 'q' {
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
			Execute(cmdBuff, data, path)
			clear(cmdBuff)
			state = NormalState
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
