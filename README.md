# yenl

Turns a YAML file into `KEY="value"` lines, ready for a `.env` file. It reads
the input in chunks, so a big file never has to fit in memory.

```yaml
# config.yaml
app_name: my-app
url: http://localhost:8080
greeting: "say \"hi\""
db:
  host: localhost
  port: 5432
  replicas:
    - r1.example.com
    - r2.example.com
tags:
  - web
  - api
```

```console
$ yenl -i config.yaml
APP_NAME="my-app"
URL="http://localhost:8080"
GREETING="say \"hi\""
DB_HOST="localhost"
DB_PORT="5432"
DB_REPLICAS="r1.example.com,r2.example.com"
TAGS="web,api"
```

## Build

You need Go (the minimum version is in `go.mod`). With `make`:

```sh
make build        # -> bin/yenl
make install      # -> $GOBIN (or $GOPATH/bin)
```

Or without it:

```sh
go build -o yenl ./cmd
```

## Usage

```sh
yenl -i config.yaml                 # print to stdout
yenl -i config.yaml -o .env         # write to a file
yenl -i config.yaml -c 4096         # read in 4 KiB chunks
yenl -i config.yaml -o .env -w      # keep .env up to date while you edit
```

| Flag                | Description                               | Default |
| ------------------- | ----------------------------------------- | ------- |
| `-i`, `-input`      | Input YAML file (required)                |         |
| `-o`, `-output`     | Output file                               | stdout  |
| `-c`, `-chunk-size` | Read chunk size in bytes, 1 to 1073741824 | 65536   |
| `-w`, `-watch`      | Convert again whenever the input changes  | off     |

The chunk size only changes how the file is read, the output is the same for
any value.

## Watch mode

`-w` (or `--watch`) converts the file once, then again every time it changes,
until you stop it with Ctrl+C:

```sh
yenl -w -i config.yaml -o .env
```

- It needs `-i`, and the input and the output can't be the same file. An input
  that doesn't exist at the start is an error.
- The file is checked every 500 ms (modification time and size). That needs
  nothing but the standard library, so builds stay static and the same on every
  platform.
- With `-o`, the output goes to a temp file next to it and is renamed into
  place, so a program reading `.env` never sees a half written file. An
  existing output keeps its permissions, a new one gets 0644.
- If the input is invalid (you are halfway through an edit, say), the error is
  logged to stderr, the previous output stays as it was and watching goes on.
  The next valid save fixes it.
- Without `-o`, every conversion is printed to stdout in full. The log lines
  go to stderr, so stdout stays clean. It is streamed, so a failed conversion
  can leave a partial block there.
- If the input is deleted, yenl waits for it to come back and converts again.
- Ctrl+C (SIGINT) and SIGTERM stop it with exit code 0.

## How keys are converted

- Names are the path to the value, joined with `_` and upper-cased:
  `db: { host: x }` becomes `DB_HOST`.
- Anything else in a name, non-ASCII letters included, becomes `_`
  (`my-var.x` becomes `MY_VAR_X`).
- An array becomes one key with its items joined by `,` and no spaces: a
  `tags:` key with the items `- web` and `- api` becomes `TAGS="web,api"`.
- Values are quoted with Go's `%q`, so `"` and `\` are escaped.
- A key with no value and no children (`empty:`) is skipped.
- Duplicate keys are not detected, you get one line per occurrence.

## Supported YAML

Supported: scalars, nested maps, block arrays of scalars (also with the dashes
at the same indent as the key), plain, "double" and 'single' quoted values,
comments, blank lines, `---`, LF and CRLF line endings.

Rejected with an error that includes the line number: block scalars (`|`, `>`),
arrays of objects, nested arrays, tab indentation, lines that are not
`key: value`.

Passed through as a plain string, not parsed: single line flow style such as
`[a, b]` or `{a: 1}`.

Not supported, and not rejected either, so the output can be wrong: anchors,
aliases and tags (`&x`, `*x`, `!!str`). They end up as plain text.

This is a small converter, not a full YAML parser. If you need the whole
language, parse with a real YAML library instead.

## How chunking works

A chunk can end anywhere: in the middle of a key, in the middle of a multi-byte
character, or between `tags:` and its first item. `internal/env` copes with
that by keeping two things between chunks: the incomplete last line, and the
parents of the current line (nested keys and the array being read).

An array is written once it is complete, which is when the next key arrives or
the input ends, so `Flush()` must be called after the last chunk. Memory use
depends on the chunk size, the longest line and the largest array, not on the
size of the file.

## Caveats

- Items are joined without escaping, so an item that contains a comma looks the
  same as two items.
- The quoting is Go's, not the shell's. If you `source` the output, `$` and
  backticks inside the double quotes are still expanded by the shell, and
  escapes like `\n` stay as two characters. Check what your `.env` loader does
  with quotes before relying on it.
- Watch mode compares modification time and size. On a file system with coarse
  timestamps (FAT, some network mounts), two edits of the same size within one
  timestamp tick can be missed.
- On Windows, renaming over the output can fail if another program has it open
  without allowing deletes. The error is logged and the write is tried again on
  the next change of the input.

## Development

```sh
make check        # format check, vet and tests
make test         # tests only
make cover        # tests with coverage
make help         # everything else
```

| Target       | What it does                                              |
| ------------ | --------------------------------------------------------- |
| `help`       | List all targets                                          |
| `all`        | `check`, then `build`                                     |
| `build`      | Build for this machine into `bin/`                        |
| `build-all`  | Cross compile for every platform into `dist/`             |
| `test`       | Run the tests                                             |
| `test-race`  | Tests with the race detector (needs a C compiler)         |
| `cover`      | Tests with coverage, prints the total                     |
| `cover-html` | Write `coverage.html`                                     |
| `vet`        | `go vet`                                                  |
| `fmt`        | Format the code                                           |
| `fmt-check`  | Fail if anything is not gofmt'ed                          |
| `tidy`       | `go mod tidy`                                             |
| `check`      | `fmt-check`, `vet` and `test`                             |
| `run`        | Run from source: `make run ARGS="-i env.yaml -c 4096"`    |
| `install`    | Install into `GOBIN`                                      |
| `checksums`  | Write `dist/SHA256SUMS`                                   |
| `release`    | `check`, cross compile and checksums                      |
| `clean`      | Remove build output and coverage files                    |

The Makefile needs a POSIX shell (Linux, macOS, WSL or Git Bash).

### Platforms

`make build-all` builds these into `dist/` as `yenl-<os>-<arch>`, with `.exe`
on Windows. Builds are static (`CGO_ENABLED=0`), so no C toolchain is needed to
cross compile.

| OS      | amd64 | arm64 |
| ------- | ----- | ----- |
| Linux   | yes   | yes   |
| macOS   | yes   | yes   |
| Windows | yes   | yes   |

One platform on its own: `make linux-arm64`, `make darwin-arm64`,
`make windows-amd64` and so on. To change the list, edit `PLATFORMS` at the top
of the Makefile (`go tool dist list` shows what your Go supports).

## Layout

```text
.
├── cmd/
│   └── main.go          flags and wiring
├── internal/
│   ├── env/             the converter and its tests
│   ├── runner/          Run (convert once) and Watch (convert on change)
│   └── yaml/            chunked file reader and the callback type
├── env.yaml             sample input
├── Makefile
└── README.md
```
