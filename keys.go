package main

// Key is a dispatch token: regular keys are their byte value, multi-byte
// escape sequences get constants above the byte range so they never collide
// (base 256: no raw byte 0-255 can equal a motion token).
type Key int

const (
	keyUp Key = iota + 256
	keyDown
	keyLeft
	keyRight
	keyDelete
)

// decodeKeys converts raw stdin bytes into key tokens. Escape sequences are
// consumed by look-ahead; a lone ESC or a sequence split across reads decodes
// as ESC itself, preserving the old per-byte semantics.
func decodeKeys(buff []byte, n int) []Key {
	keys := make([]Key, 0, n)

	for i := 0; i < n; i++ {
		b := buff[i]

		if b == 27 && i+2 < n && buff[i+1] == '[' {
			if buff[i+2] == '3' && i+3 < n && buff[i+3] == '~' {
				keys = append(keys, keyDelete)
				i += 3
				continue
			}
			switch buff[i+2] {
			case 'A':
				keys = append(keys, keyUp)
				i += 2
				continue
			case 'B':
				keys = append(keys, keyDown)
				i += 2
				continue
			case 'C':
				keys = append(keys, keyRight)
				i += 2
				continue
			case 'D':
				keys = append(keys, keyLeft)
				i += 2
				continue
			}
		}

		keys = append(keys, Key(b))
	}

	return keys
}
