package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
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

func PrintChunk(data []byte, offset int, indexs []int, kwLen int, state State, cmdBuff []byte, cursor int) error {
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
	addr := offset

	for chunk := range slices.Chunk(data[offset:], 16) {
		if maxLines <= 0 {
			break
		}

		fmt.Printf("%08x    ", addr)
		red := false
		for idx, sub := range chunk {
			if InMatch(indexs, kwLen, colorOffset) {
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
			if InMatch(indexs, kwLen, addr+idx) {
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

	if state != NormalState {
		if state == ErrorState {
			fmt.Printf("\x1b[%d;1H\x1b[31m! %s\x1b[39m", termHeight, cmdBuff)
		} else {
			fmt.Printf("\x1b[%d;1H%s", termHeight, cmdBuff)
			// reposition the cursor if it sits inside the buffer
			if cursor < len(cmdBuff) {
				fmt.Printf("\x1b[%dD", len(cmdBuff)-cursor)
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

	state := NormalState
	buff := make([]byte, 8) // room for escape sequences (Delete is ESC [ 3 ~, 4 bytes)
	offset := 0
	keywordLen := 0
	cmdBuff := make([]byte, 0, 128)
	cursor := 0 // index into cmdBuff, kept in [2, len(cmdBuff)] in Command/Search states
	indexs := []int{}

Main:
	for {
		if err := PrintChunk(data, offset, indexs, keywordLen, state, cmdBuff, cursor); err != nil {
			log.Fatal(err)
		}

		n, err := os.Stdin.Read(buff)
		if err != nil {
			log.Fatal(err)
		}

		// stdin can deliver several bytes at once; handle each of them
		for i := 0; i < n; i++ {
			b := buff[i]

			// consume escape sequences (arrows, Delete); ErrorState keeps "any key dismisses"
			if state != ErrorState && b == 27 && i+2 < n && buff[i+1] == '[' {
				if buff[i+2] == '3' && i+3 < n && buff[i+3] == '~' {
					// Delete: remove the byte under the cursor (Command/Search only)
					if (state == CommandState || state == SearchState) && cursor > 2 && cursor < len(cmdBuff) {
						cmdBuff = slices.Delete(cmdBuff, cursor, cursor+1)
					}
					i += 3
					continue
				}
				if buff[i+2] == 'C' || buff[i+2] == 'D' {
					// Right / Left motion, clamped to the prompt and buffer end (Command/Search only)
					if state == CommandState || state == SearchState {
						if buff[i+2] == 'C' && cursor < len(cmdBuff) {
							cursor++
						} else if buff[i+2] == 'D' && cursor > 2 {
							cursor--
						}
					}
					i += 2
					continue
				}
				if buff[i+2] == 'A' || buff[i+2] == 'B' {
					// Up / Down: scroll in Normal state, ignored in Command/Search
					if state == NormalState {
						if buff[i+2] == 'B' {
							if offset+16 <= len(data)-1 {
								offset += 16
							}
						} else {
							offset -= 16
							if offset < 0 {
								offset = 0
							}
						}
					}
					i += 2
					continue
				}
			}

			if state == ErrorState {
				// Any keypress dismisses the error
				cmdBuff = cmdBuff[:0]
				cursor = 0
				state = NormalState
				fmt.Print("\x1b[?25l")
			} else if state == NormalState && b == 'q' {
				break Main
			} else if state == NormalState && b == 'j' {
				if offset+16 <= len(data)-1 {
					offset += 16
				}
			} else if state == NormalState && b == 'k' {
				offset -= 16
				if offset < 0 {
					offset = 0
				}
			} else if state == NormalState && b == ':' {
				state = CommandState
				cmdBuff = append(cmdBuff, ": "...)
				cursor = 2
				fmt.Print("\x1b[?25h")
			} else if state == NormalState && b == '/' {
				state = SearchState
				cmdBuff = append(cmdBuff, "/ "...)
				cursor = 2
				fmt.Print("\x1b[?25h")
			} else if state == CommandState && b == 27 {
				// ESC
				cmdBuff = cmdBuff[:0]
				cursor = 0
				state = NormalState
				fmt.Print("\x1b[?25l")
			} else if state == SearchState && b == 27 {
				// ESC
				cmdBuff = cmdBuff[:0]
				cursor = 0
				state = NormalState
				fmt.Print("\x1b[?25l")
			} else if (state == CommandState || state == SearchState) && (b == 127 || b == 8) {
				// Backspace (127 = common DEL, 8 = old terminals)
				if cursor > 2 {
					cmdBuff = slices.Delete(cmdBuff, cursor-1, cursor)
					cursor--
				}
			} else if state == CommandState && b == 13 {
				// CR
				err := Execute(cmdBuff, data, path)
				cmdBuff = cmdBuff[:0]
				cursor = 0
				if err != nil {
					cmdBuff = append(cmdBuff, err.Error()...)
					state = ErrorState
				} else {
					state = NormalState
				}
				fmt.Print("\x1b[?25l")
			} else if state == SearchState && b == 13 {
				// CR
				kw := string(cmdBuff[2:])
				cmdBuff = cmdBuff[:0]
				cursor = 0
				var keywrd []byte
				if kw == "" {
					cmdBuff = append(cmdBuff, "no keyword"...)
					state = ErrorState
				} else if strings.HasPrefix(kw, "0x") {
					keywrd, err = hex.DecodeString(kw[2:])
					if err != nil {
						cmdBuff = append(cmdBuff, fmt.Sprintf("invalid hex keyword: %q", kw)...)
						state = ErrorState
					}
				} else {
					keywrd = []byte(kw)
				}
				if state != ErrorState {
					indexs = Search(data, keywrd)
					keywordLen = len(keywrd)
					state = NormalState

					if len(indexs) == 0 {
						cmdBuff = append(cmdBuff, fmt.Sprintf("%v not found", keywrd)...)
						state = ErrorState
					}
				}

				fmt.Print("\x1b[?25l")
			} else if state != NormalState {
				cmdBuff = slices.Insert(cmdBuff, cursor, b)
				cursor++
			}
		}
	}
}
