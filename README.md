<p align="center"><b>48 65 78 69</b></p>

<h1 align="center">hexi</h1>

<p align="center">A vim-like hex editor for the terminal — fast, tiny, zero runtime dependencies.</p>

Files are mmap'd (`MAP_SHARED`), so edits go straight to disk. Only deps: `golang.org/x/term` + `x/sys`.

## Build & run

```sh
go build -o hexi .
./hexi <file>                   # edit a file (read-only files browse fine)
./hexi -m 0x<addr> -s <size>    # memory mode: physical memory via /dev/mem (root)
./hexi -f <ms> [-r] <file|…>    # external-change refresh period in ms (default 100, min 16)
```

## Keys

| Key | Action |
|---|---|
| `j` / `k`, arrows | scroll one row |
| `/text` · `/0xhex` | search ASCII text or hex bytes — then `n`/`p` to cycle matches |
| `:` | command mode (Enter runs, ESC cancels) |
| `q` | quit |

## Commands

```
:w <0xaddr> <0xvalue> <0xsize>   write a little-endian value (max 8 bytes)
:b / :e                          jump to beginning / end of file
:0x<addr>                        go to address
:h                               help
```

Matches light up **red**, the current match **white**; `:w`-written bytes are marked yellow. Changes made outside hexi are detected and repainted automatically — no reload needed.