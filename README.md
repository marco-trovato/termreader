# termreader

A terminal reader for e-books and Markdown, in one program. It opens them full
screen, or prints them to stdout.

## Supported formats

| Format | Usual extensions | Notes |
|---|---|---|
| EPUB | `.epub` | EPUB 2 and 3, with their tables of contents (`nav` / `ncx`) |
| MOBI (MOBI 6) | `.mobi`, `.prc`, `.azw` | Uncompressed, PalmDOC or HUFF/CDIC compressed |
| KF8 / AZW3 | `.azw3` | Including hybrid MOBI + KF8 files (the KF8 part is read) |
| PalmDOC | `.pdb`, `.prc` | |
| Markdown | `.md`, `.markdown` | CommonMark and GitHub extensions, see below |
| Plain text | `.txt` or anything else | Rendered as Markdown |

The format is detected from the file's **content**, not its name: a ZIP file is
read as EPUB, a Palm database as MOBI/KF8/PalmDOC, and any other file without
NUL bytes as Markdown. Book text may be UTF-8 or Windows-1252. DRM-encrypted
books are **not** supported.

Because plain text is treated as Markdown, single line breaks join into one
paragraph, and characters such as `#` or `*` act as formatting.

## Screenshots

ePub Book:
![ePub](epub.jpg)

Mobi Book:
![Mobi](mobi.jpg)

Markdown document:
![Markdown](markdown.jpg)

## Speed and memory

Books are decoded on demand, so large files don't have to fit in memory:

- **EPUB**: only the ZIP directory is read at start; chapters are streamed.
- **MOBI / KF8 / PalmDOC**: text is decompressed one record at a time.
- **HUFF/CDIC**: libmobi decodes the book once into a temporary file (needing
  disk space about the size of the text), which is removed on exit.
- The reader keeps a window of about 6000 lines.

Markdown and text files are loaded and laid out whole.

## Quick start

```sh
./termreader book.epub              # full-screen reader
./termreader book.azw3
./termreader README.md              # Markdown, same reader
./termreader a.md b.mobi c.epub     # several files, one chapter list
./termreader -resume book.mobi      # continue where you stopped
./termreader -dump book.epub | less # print instead
./termreader -p README.md           # print through a pager
cat README.md | ./termreader        # Markdown from a pipe ("-" also means stdin)
```

Flags must come before file names.

## Two ways to read

**Full-screen reader**: used when stdout is a terminal. A header shows the
title, author, format and chapter; a status bar shows page, line, percentage and
chapter title.

**Printing**: used with `-dump`, `-p`, or when stdout is redirected.

- Markdown is printed as styled text.
- Books are printed as plain text (bold, italic, underline and strikethrough
  are kept on a terminal, in the pager, or with `-color always`).
- A file that can't be read is reported on stderr, the rest are still printed,
  and the exit status is non-zero.

## Keys

| Key | Action |
|---|---|
| `Space`, `n`, `Enter`, `PgDn`, `Right` | next page |
| `p`, `PgUp`, `Left` | previous page |
| `j` / `k`, `Down` / `Up` | scroll one line |
| `]` / `[` | next / previous chapter |
| `/` | search forward, across chapters (empty input repeats the last search) |
| `t` | contents and headings; type a number and `Enter` to jump |
| `g` | go to a page (a page is 50 lines) |
| `r` | redraw |
| `?`, `h` | help |
| `q`, `Ctrl-C` | quit |

Paging past the end or start of a chapter continues into the next or previous
one.

## Options

| Option | Effect |
|---|---|
| `-w N`, `-width N` | Wrap width. Default: terminal width; when printing Markdown to a pipe, `$COLUMNS` or 80 (books: 80) |
| `-height N` | Override the terminal height (more than 6) |
| `-resume` | Save and restore the reading position |
| `-dump` | Print to stdout instead of opening the reader |
| `-chapter N` | Print only chapter N (0-based) |
| `-p`, `-pager` | Print through `$PAGER` (default `less -RFX`) |
| `-color always\|auto\|never` | Colour. Default `always`, even when piped. `auto` colours only on a terminal. `NO_COLOR` is honoured unless `-color` is given |
| `-images auto\|sixel\|blocks\|never` | Images. `auto` uses sixel if the terminal supports it, else blocks; `never` turns images off |
| `-no-images` | Same as `-images never` |
| `-remote` | Allow fetching `http(s)` images in Markdown |

`-width` must be more than 20 for books and for the full-screen reader.

---

# Features

## Markdown features

**Blocks**
- ATX (`#`) and setext headings. Levels 1 and 2 are underlined, levels 3 to 6
  have a `###` prefix, and each level has its own colour.
- Word-wrapped paragraphs and nested blockquotes.
- Bulleted lists (`•`, `◦`, `▪` by depth), numbered lists that keep their start
  number, tight and loose lists.
- Task lists (`☑` / `☐`), with completed items struck out.
- Definition lists, footnotes, horizontal rules.
- YAML front matter and raw HTML, shown dimmed.

**Inline**
- Bold, italic, strikethrough, inline code.
- Links as coloured underlined text followed by the URL; bare URLs are linked
  too. Links are clickable in terminals with OSC 8 support.
- Hard line breaks, `<br>`, backslash escapes, HTML entities.
- Smart typography: curly quotes, dashes, ellipses.

**Tables**
- Box-drawn, with column alignment (`:---`, `:---:`, `---:`).
- Columns shrink and cells wrap to fit the width; wide (CJK) characters line up.
- Shaded header and alternating rows. Cells can hold inline formatting.

**Code blocks**
- Shaded box with syntax highlighting and the language name.
- Long lines wrap inside the box; tabs become four spaces.

With `-color never`, markers such as `**bold**` and `` `code` `` are kept so the
structure stays visible.

## Book features

- Chapters and table of contents (EPUB). MOBI, KF8 and PalmDOC books are one
  continuous chapter, and headings appear in `t` as you read past them.
- Headings, **bold**, *italic*, underline and ~~strikethrough~~, from HTML tags
  (`b`, `strong`, `i`, `em`, `u`, `ins`, `s`, `strike`, `del`), from `style`
  attributes, and from the CSS of EPUB and KF8 books. Only simple selectors are
  read (`p`, `.name`, `p.name`); other CSS is ignored.
- Images in the text flow, including SVG-wrapped covers.

## Images

Images are drawn as **sixel** graphics when the terminal supports it, in the
reader and in printed output, for books and Markdown alike. An image that is
partly scrolled off the screen is cropped. In the
reader, images are shown as blocks while scrolling and turn into sixel once it
pauses (150 ms), which avoids flicker. Otherwise character blocks are used:

| Fallback | Drawn as |
|---|---|
| Markdown | colour half-blocks (`▀`) |
| Books | colour quadrant blocks, dithered; grayscale ASCII when piped |

Printing through a pager or to a pipe uses blocks (`-images sixel` forces sixel
into a pipe). `-images blocks` turns sixel off.

- Formats: PNG, JPEG, GIF (first frame) and BMP; also WebP in Markdown and EPUB.
- Markdown images can be local files (relative to the document) or `data:` URIs,
  plus `http(s)` with `-remote` (10 s timeout, 20 MB limit). An image that can't
  be shown is replaced by its alt text and URL.
- Sixel is detected on Konsole 22.04+, foot, WezTerm, iTerm2, mlterm and others;
  `-images sixel` forces it. The reader also needs the terminal to report its
  cell size in pixels, unless forced.
- Truecolor is used when the terminal reports it, otherwise 256 colours.
- Markdown images need colour, and images inside tables or headings show as text.

## Resume

With `-resume`, the position is saved per file (or per set of files) in
`~/.config/termreader/positions.json`. If that file does not exist yet, positions
from `~/.config/ebookterm/positions.json` are read. Without `-resume` no config
file is written. Positions are line numbers, so they are approximate if the
terminal width has changed. Input from stdin is not saved.

---

## Build (cgo matters)

Requirements: Linux, Go 1.26.10 (newer `go` commands fetch it automatically),
gcc, and the zlib and libxml2 development packages.

```sh
sudo apt install gcc zlib1g-dev libxml2-dev   # Debian / Ubuntu
CGO_ENABLED=1 CGO_CFLAGS="-O3" go build -trimpath -buildvcs=false -ldflags "-s -w" -o termreader .
```

This is the **release** build: `-ldflags "-s -w"` strips the symbol table and
debug data, `-trimpath` removes local paths from the binary, and `-O3` optimises
the C code.

**cgo must be enabled to read HUFF/CDIC-compressed MOBI/AZW3 files.** It needs
gcc, `zlib1g-dev` and `libxml2-dev`. A build with `CGO_ENABLED=0` still works
and reads every other format, including other MOBI files, but rejects HUFF/CDIC
books with an error. See [Building](#building) for details.

All Go dependencies are in `vendor/` and libmobi is in `third_party/`, so keep
the whole directory together. `CGO_ENABLED=0 go build .` needs neither gcc nor
those packages, but cannot open HUFF/CDIC books.
the whole directory together. `CGO_ENABLED=0 go build .` needs neither gcc nor
those packages, but cannot open HUFF/CDIC books.

Run the tests with `go test ./...`.

## Licences

libmobi (Copyright Bartek Fabiszewski) is statically linked and licensed under
LGPL-3+: see `third_party/libmobi/root/usr/share/doc/libmobi0t64/copyright`.
The Go dependencies carry their licences in `vendor/`.
