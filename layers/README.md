# layers

Reads a Go module's layer table: the one YAML file that names the module's packages, the layer each sits in, what each may import, and which package owns each outside library.

```go
import "github.com/birdtable/hatch/layers"
```

```go
table, err := layers.Parse([]byte(`module: example.com/shop
layers:
  - layer: entry
    kind: edge
    packages: [cmd/shop]
    may: [internal/app]
    holds: the program's main
    why: only the entry wires the program
  - layer: app
    kind: pure
    packages: [internal/app]
    std: [errors]
    holds: the use cases
    why: the use cases reach no world
`))
if err != nil {
	return err
}
fmt.Println(table.May("cmd/shop", "internal/app", false)) // true
fmt.Println(table.May("internal/app", "cmd/shop", false)) // false
```

`Parse` holds the table to itself and refuses one that contradicts itself, naming each fault. The queries (`May`, `RowOf`, `Owner`, `Effect`, `PureMay` and the rest) then answer what may import what, for a test of your repository that walks its own imports. The package reads no file and walks no imports itself.

## Built on

[go.yaml.in/yaml/v3](https://pkg.go.dev/go.yaml.in/yaml/v3) reads the table's YAML. The value of a key of your own is handed back as its `*yaml.Node`.

## What it adds

One table of a module's layers and outside libraries, checked against itself, and the queries over it.

## Configured by

Your program. It reads the file and passes the bytes to `Parse`, and the table names the layers, packages, libraries and programs. `Extra` names keys of your own that the table may hold, and `Pending` names packages that are planned and in no row yet.

## Reference

[pkg.go.dev](https://pkg.go.dev/github.com/birdtable/hatch/layers) has every name. The package is public, and its exported surface is held by the files in `api/`.
