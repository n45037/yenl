# yenl

Turns a YAML file into `KEY="value"` lines, ready for a `.env` file, and a
`.env` file back into the same YAML. It reads YAML in chunks, so a big file
never has to fit in memory, and in watch mode it keeps the two files in step.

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

And back, with `config.yaml` coming out exactly as it was:

```sh
yenl -i config.yaml -o .env
yenl -r -i .env -o config.yaml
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
yenl -r -i .env -o config.yaml      # .env to YAML
yenl -i config.yaml -o .env -w      # keep both files up to date while you edit
yenl -h                             # show the help
```

| Flag                | Description                               | Default |
| ------------------- | ----------------------------------------- | ------- |
| `-i`, `-input`      | Input YAML file (required)                |         |
| `-o`, `-output`     | Output file                               | stdout  |
| `-c`, `-chunk-size` | Read chunk size in bytes, 1 to 1073741824 | 65536   |
| `-r`, `-reverse`    | The input is a `.env` file, write YAML    | off     |
| `-w`, `-watch`      | Keep input and output in step (see below) | off     |
| `-h`, `-help`       | Show the help and exit                    |         |
| `-v`, `-version`    | Show current yenl version                 |         |

A flag can start with one or two dashes, so `-w`, `-watch` and `--watch` all
work, and so do `-h` and `--help`. The help goes to stdout and the exit code is
0. A wrong flag prints the help to stderr instead and exits with 2.

The chunk size only changes how the file is read, the output is the same for
any value.

## From .env back to YAML

`-r` (or `--reverse`) reads a `.env` file and writes YAML:

```sh
yenl -r -i .env -o config.yaml
```

The names in a `.env` don't say where the keys were. `MY_OBJ_NAME` could come
from `my_obj:` with `name:` below it, from `my:` then `obj:` then `name:`, or
from a key called `my_obj_name`. The conversion to `.env` throws that away. So
the YAML that is already in the output file is the guide, and `.env` to YAML is
an update of that file, not a rewrite:

- Every line of the `.env` is matched with the names the existing keys would
  produce. Only the values that differ are changed, in place and in the quoting
  they had. Comments, blank lines, key order, indentation, line endings and
  every value that did not change stay exactly as they were. That is why
  `yenl -i config.yaml -o .env` followed by `yenl -r -i .env -o config.yaml`
  leaves `config.yaml` byte for byte as it was.
- A key with `- items` below it stays a list. Its value in the `.env` is split
  at the commas and the items are updated one by one, added or removed.
- A key that gave a line before and has none now is removed. A key with no
  value and no children never gave a line, so it stays.
- A line that no key matches is added. It goes below the deepest existing key
  its name starts with, and the rest of the name is split at the underscores
  into lower case keys: next to an existing `db:`, `DB_POOL_SIZE` becomes
  `pool:` with `size:` below it. If that would collide with a value that is
  already there (`DB_HOST_NAME` when `db.host` has a value) the parts stay
  together: `host_name`. Names with empty parts (`A__B`, `_X`) stay one key.
- A new value with commas and no blanks around them (`a,b,c`) becomes a list.
  `Hello, world` does not.
- A name that is a value and also the start of other names (`DB` next to
  `DB_HOST`, when `db:` has keys below it) is an error that names the line. Then
  nothing is written.
- Values are written plain when that reads back as the same text, double quoted
  otherwise (`"a: b"`, `""`, `" lead"`, `"two\nlines"`).

With nothing to learn from, because there is no `-o` or the file does not exist
yet, all there is are the names, so every `_` is a level. `MY_VAR="abcd"` gives
`my:` with `var: abcd` below it. The values come back, the layout of the
original can't.

A `.env` file can hold `NAME="value"` (with Go escapes, which is what yenl
writes, plus `\$` and `` \` ``), `NAME='value'`, `NAME=value`,
`export NAME=value`, `# comments` and a `# comment` after a value. Variables are
not expanded and a quoted value can't run over several lines. Names are upper
cased and anything but `A-Z0-9_` in them becomes `_`. A name that comes twice
takes the last value. A `.env` with no entries (empty, or only comments) is refused if the YAML has
values, so a file that was caught half written can't empty it. Errors say which
file and which line.

This direction keeps both files in memory, the `.env` and the YAML, because it
edits text. Going from YAML to `.env` still streams.

## Watch mode

`-w` (or `--watch`) converts once, then keeps going until you stop it with
Ctrl+C. With `-o` it watches both files and keeps them in step:

```sh
yenl -w -i config.yaml -o .env
```

- When the YAML changes the `.env` is written. When the `.env` changes the YAML
  is updated, as described above, so its comments and layout are kept.
- Only the file that did not change is written, and not at all if it would come
  out the same. So the two never set each other off. A `.env` you edited by hand
  is left as it is, comments and all, while the YAML follows it. It is written
  again, from scratch, when the YAML changes.
- When yenl starts and the two differ, and when both change at once, the file
  modified last wins. A tie goes to the input (`-i`). With `-r` the `.env` is
  the input.
- A file is converted once it has stood still for a moment (up to 100 ms), so
  one that is still being written is not read half way.
- If a file is invalid (you are halfway through an edit, say), the error is
  logged to stderr with its name and line, the other file stays as it was and
  watching goes on. The next valid save fixes it.
- An output that is deleted is written again. An input that is deleted is waited
  for, and converted when it returns.
- It needs `-i`, and the input and the output can't be the same file. An input
  that doesn't exist at the start is an error.
- The files are checked every 500 ms (modification time and size). That needs
  nothing but the standard library, so builds stay static and the same on every
  platform.
- With `-o`, a file is written through a temp file next to it that is renamed
  into place, so a program reading `.env` never sees a half written file. An
  existing file keeps its permissions, a new one gets 0644.
- Without `-o`, only the input is watched and every conversion is printed to
  stdout in full (YAML, with `-r`). The log lines go to stderr, so stdout stays
  clean. It is streamed, so a failed conversion can leave a partial block there.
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

The YAML in the output file of `-r` has to be inside the same limits, and is
rejected with the same errors.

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
size of the file. (Not in the other direction, see above.)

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
- On Windows, renaming over a file can fail if another program has it open
  without allowing deletes. The error is logged and the write is tried again on
  the next change of the file it comes from.
- A `.env` is rewritten from scratch whenever the YAML changes, so comments you
  put in it are gone after that. The YAML is only ever edited in place.
- Two keys that give the same name (`my-var` and `my_var` both give `MY_VAR`)
  can't be told apart in a `.env`. Going back, both get the last value.
- Everything in a `.env` is text. A new value written plain, such as `8080` or
  `true`, is read by a YAML parser as a number or a boolean, like it would be if
  you had typed it. One that needs quotes gets them.
- Without a YAML to go by, `a,b` becomes a list and the layout follows the
  underscores. That is a guess, and a wrong one for a text that happens to have
  a comma in it. With the YAML there, the YAML decides.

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
│   ├── main.go          flags, help and wiring
│   └── main_test.go     runs the real binary: help, usage errors, round trip
├── internal/
│   ├── env/             YAML to .env (Converter), .env to YAML (DotenvParser,
│   │                    YAMLDoc) and their tests
│   ├── runner/          Run (convert once) and Watch (keep two files in step)
│   └── yaml/            chunked file reader and the callback type
├── env.yaml             sample input
├── Makefile
└── README.md
```
