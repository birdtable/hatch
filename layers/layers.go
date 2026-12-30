// Package layers reads a Go module's layer table: the one file that names the module's packages, the layer
// each sits in, what each may import, and which package owns each outside library. Parse holds the table
// to itself and refuses one that contradicts itself, naming each fault; the queries then answer what may
// import what, for a test of the repository that walks its own imports.
//
// Built on: go.yaml.in/yaml/v3, which reads the table's YAML.
// Adds: one table of a module's layers and outside libraries, held to itself, and the queries over it.
// Configured by: the caller. The table's bytes are its own, and so are the options Extra and Pending.
//
// The table is YAML. Its keys are fixed, and a key Parse does not read is refused, unless the caller names
// it with Extra: the table may then hold keys of the caller's own, which Parse hands back unread.
//
// This package is public, and held by api/ like a library's API: a change to an exported name is a line of
// the changelog.
package layers

import (
	"errors"

	"go.yaml.in/yaml/v3"
)

// The kinds of layer.
const (
	// KindPure is a layer whose non-test files import only the standard packages its row lists, the module's
	// packages its row may import, and the pure libraries it owns.
	KindPure = "pure"
	// KindEdge is an entry point, which reaches the process and the terminal itself.
	KindEdge = "edge"
	// KindHost is a layer of adapters: the packages that reach the world, and the ones that start outside
	// programs.
	KindHost = "host"
	// KindStandIn is a test-only package with files of its own, imported from _test.go files only.
	KindStandIn = "stand-in"
	// KindTests is a package of _test.go files only.
	KindTests = "tests"
)

// kinds are the kinds, in the order an error names them.
var kinds = []string{KindPure, KindEdge, KindHost, KindStandIn, KindTests}

// ErrTable is a layer table that cannot be read as one, or that contradicts itself.
var ErrTable = errors.New("the layer table")

// ErrOption is an option of Parse that cannot be followed: an Extra key the table reads itself, or one in a
// place no extra key may be.
var ErrOption = errors.New("a layer table option")

// Table is a module's layer table.
type Table struct {
	// Module is the module path every package path of the table is relative to.
	Module string
	// About is the table's opening paragraph.
	About string
	// DocFile and LintFile are the files rendered from the table, from the repository root, and LintBase and
	// LintProject the two files the lint file is joined from with it: the shared base and the project's own.
	// Each is empty when the table names none.
	DocFile, LintFile, LintBase, LintProject string
	// Rows are the layers, in the order written.
	Rows []Row
	// Effects are the packages only an edge or a host layer imports: a path holds the packages below it, and
	// a path ending in $ is that package alone. EffectsWhy is the reason a breach says, and EffectCalls are
	// calls, written package path dot name, that reach the world from a package a pure layer may import.
	Effects     []string
	EffectsWhy  string
	EffectCalls []string
	// External is every outside library, each with its one owner.
	External []External
	// Programs are the outside programs, each with the one adapter package that starts it.
	Programs []Program

	pending map[string][]string
	extra   map[string]*yaml.Node
}

// Row is one layer.
type Row struct {
	Layer, Kind string
	// Packages are the layer's packages, relative to the module.
	Packages []string
	// Patterns are folders whose every package below joins the layer, written folder/...: a new package
	// there is no new line. A pattern is also a name a row may list in May, and an owner may sit below one.
	Patterns []string
	// Carves are the packages another row lists that one of this row's patterns holds: the row gives each
	// up to the row that lists it, and says so here.
	Carves []string
	// Holds says what the layer's packages hold.
	Holds string
	// May are the module's packages and patterns the layer's packages may import, beside their own and, from
	// a test, the stand-ins.
	May []string
	// Std are the standard packages a pure layer's non-test files may import, each exactly. Only a pure row
	// has the key, and it may list none.
	Std []string
	// Why is the reason a forbidden import says.
	Why string

	extra map[string]*yaml.Node
}

// External is an outside library, by import path, and the package that owns it: the one package of the
// module that imports it.
type External struct {
	// Path is the library's import path; it owns the packages below it too.
	Path string
	// Owner is the package that imports the library, or empty for a library imported nowhere, which then
	// says why it is listed.
	Owner, Why string
	// Within are patterns whose every package may import the library beside the owner.
	Within []string
	// Also are the other owners: packages that import the library beside the owner, each with the token of
	// the work that moves it off, or why it stays.
	Also []Also
	// Pure is a library a pure package may import, when that package owns it.
	Pure bool
	// Replaces are the import paths this library took the place of.
	Replaces []string

	extra map[string]*yaml.Node
}

// Also is one other owner of a library. Exactly one of Until and Why is set: Until names the work that ends
// it, in whatever token the project tracks work by, and Why says why it stays.
type Also struct {
	Owner, Until, Why string
	// Files narrows the owner to some of its files: TestsOnly is its test files, any other item one file of
	// its folder by name. None means the whole folder.
	Files []string
}

// TestsOnly is the item of Also.Files that stands for an owner's test files.
const TestsOnly = "tests"

// Program is an outside program and the one adapter package, a package of a host row, that starts it.
//
// Programs compare with ==. Two that hold keys named with Extra are equal only when they are copies of one
// parsed row, however alike the two rows were written.
type Program struct {
	Name, Adapter string
	// File is the one file of the adapter that starts the program, or empty for the whole package.
	File string

	// extra is behind a pointer so that Program stays comparable; nil when the row holds no extra key.
	extra *map[string]*yaml.Node
}

// An Option changes what Parse takes.
type Option func(*options)

type options struct {
	extra   []string
	pending []pending
}

type pending struct {
	layer string
	pkgs  []string
}

// Extra names keys of the caller's own that the table may hold, which Parse then hands back unread through
// Table.Extra, Row.Extra, External.Extra and Program.Extra. A key is a top-level key by its name, a key of
// the renders map as renders.<name>, a key of each row of layers as layers.<name>, a key of each library row
// as external.<name>, and a key of each program row as programs.<name>. An also takes no extra key. A key
// Parse reads itself is refused with ErrOption.
func Extra(keys ...string) Option {
	return func(o *options) { o.extra = append(o.extra, keys...) }
}

// Pending names packages of the layer that are in no row yet: the caller's own plan names them. Each counts
// as a package of the table where a row's may, an owner, an also or a within names it, and a row with none
// of its own but a pending one is not empty. A pending package is in no row, so RowOf does not find it.
func Pending(layer string, pkgs ...string) Option {
	return func(o *options) { o.pending = append(o.pending, pending{layer, pkgs}) }
}

// Extra is the value of a top-level or renders key the caller named with Extra, or nil when the table does
// not hold it.
func (t *Table) Extra(key string) *yaml.Node { return t.extra[key] }

// Extra is the value of a row key the caller named with Extra, as layers.<name>, or nil when the row does
// not hold it.
func (r Row) Extra(key string) *yaml.Node { return r.extra[key] }

// Extra is the value of a library row key the caller named with Extra, as external.<name>, or nil when the
// row does not hold it.
func (e External) Extra(key string) *yaml.Node { return e.extra[key] }

// Extra is the value of a program row key the caller named with Extra, as programs.<name>, or nil when the
// row does not hold it.
func (pr Program) Extra(key string) *yaml.Node {
	if pr.extra == nil {
		return nil
	}
	return (*pr.extra)[key]
}

// Pending are the packages Pending named for the layer, in the order named.
func (t *Table) Pending(layer string) []string { return t.pending[layer] }
