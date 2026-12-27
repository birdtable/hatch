package namelist_test

import (
	"fmt"
	"strings"

	"github.com/birdtable/hatch/namelist"
)

// Example finds a made-up name. Its list lines are made as the example runs,
// and in use they are made once and kept in a file.
func Example() {
	lines, err := namelist.Lines("Quillfax Ostrava", false)
	if err != nil {
		fmt.Println(err) //nolint:forbidigo // cli.errors.3: an Example's Output is read from standard output
		return
	}
	list, err := namelist.Read([]byte(strings.Join(lines, "\n")))
	if err != nil {
		fmt.Println(err) //nolint:forbidigo // cli.errors.3: an Example's Output is read from standard output
		return
	}
	for _, m := range list.Find("see quillfaxOstrava and QUILLFAX OSTRAVA") {
		fmt.Println(m.Start, m.End) //nolint:forbidigo // cli.errors.3: an Example's Output is read from standard output
	}
	// Output:
	// 4 19
	// 24 40
}
