# namelist

Reads a list of forbidden names, each held as a SHA-256, and finds them in a text. The names are never in the clear: a find says where a name stands, and not which it is.

```go
import "github.com/birdtable/hatch/namelist"
```

```go
lines, err := namelist.Lines("Quillfax Ostrava", false) // a made-up name
if err != nil {
	return err
}
list, err := namelist.Read([]byte(strings.Join(lines, "\n")))
if err != nil {
	return err
}
for _, m := range list.Find("see quillfaxOstrava and QUILLFAX OSTRAVA") {
	fmt.Println(m.Start, m.End) // 4 19, then 24 40
}
```

`Lines` makes the list lines for a name written in the clear. In use you make them once and keep them in a file, so your repository need not hold the name.

A list line is the SHA-256, in hex (64 digits), of a name folded to lower case, its words joined by one space, run together or hyphenated, as `Lines` writes them. A letter count and a note may follow. A hash of the name as written, with a capital, is accepted and never found, so make the lines with `Lines`. With a letter count, the name is also found inside a longer word. A blank line and a line that starts with `#` are passed over, and any other line is refused.

Make a `List` with `Read`: `Find` panics on any other, since any answer would look like a clean text. `Find` reads the text as UTF-8, and any other byte parts words, so decode another encoding first.

## Built on

The standard library: `crypto/sha256` and `encoding/hex` for the hashes, `regexp` for the words of a text, and `unicode`'s tables for their case and script.

## What it adds

A list of names held by their hashes, the lines such a list holds for a name, and the search for a listed name in a text, whatever its letter case and whether its words are apart, run together or hyphenated, also beside a letter of another script.

## What you configure

Your program. It reads the list's file and passes the bytes to `Read`, brings the text to `Find`, and chooses what to print. The package opens no file, runs no command and reads no variable.

## Reference

[pkg.go.dev](https://pkg.go.dev/github.com/birdtable/hatch/namelist) has every name. The package is public, and its exported surface is held by the files in `api/`.
