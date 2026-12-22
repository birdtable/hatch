package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/birdtable/hatch/internal/budget"
)

// hostKind is the kind of host the tier runs on, as budgets.yaml's host line names it: the system and the
// processor, "Darwin-arm64", "Linux-x86_64". The toolchain says which it is (go env GOHOSTOS and GOHOSTARCH),
// as no code of the repository reads runtime.GOOS. A Windows host is "Windows-x86_64" where the shell's
// uname said MINGW64_NT-10.0-.. and the same processor.
func hostKind(ctx context.Context) (kind, system string, err error) {
	var out strings.Builder
	code, err := start(ctx, "go", "", nil, time.Minute, &out, io.Discard, "env", "GOHOSTOS", "GOHOSTARCH")
	if err != nil {
		return "", "", err
	}
	fields := strings.Fields(out.String())
	if code != 0 || len(fields) != 2 {
		return "", "", fmt.Errorf("go env GOHOSTOS GOHOSTARCH exited %d and printed %q", code, out.String())
	}
	return kindOf(fields[0], fields[1]), fields[0], nil
}

// kindOf is the kind of host the toolchain's system and processor names make.
func kindOf(system, arch string) string {
	name := map[string]string{"linux": "Linux", "darwin": "Darwin", "windows": "Windows"}[system]
	if name == "" {
		name = system
	}
	if arch == "amd64" {
		arch = "x86_64"
	}
	return name + "-" + arch
}

// budgetID is the row of budgets.yaml a tier is held to on a host of this kind, "" when none applies: none on
// a hosted runner, whatever its kind, checked before the kind (a hosted macOS runner is of the kind the file
// names, and the job's timeout holds it); else the tier's own row on the kind of host the file names; the
// tier's -session row on a release session (Linux or Windows, x86-64), where the file has one; and none on
// any other host.
func budgetID(kind, host, tier string, onRunner, hasSession bool) string {
	switch {
	case onRunner:
		return ""
	case kind == host:
		return tier
	case (kind == "Linux-x86_64" || kind == "Windows-x86_64") && hasSession:
		return tier + "-session"
	}
	return ""
}

// hostLine is the host budgets.yaml names: the text after "host:" on its line.
var hostLine = regexp.MustCompile(`(?m)^host: *(.*)$`)

// rowExpr is one row of budgets.yaml, as the Taskfile gave hatch budget.
const rowExpr = `^(?P<id>[a-z-]+): (?P<limit>[0-9]+)$`

// held holds a tier to its budget in budgets.yaml: the elapsed seconds since start, judged by hatch budget.
// A pre-commit or pre-push over its budget passes when the 1-minute load sampled as the tier started, load, is
// above 15, or, on Windows, which keeps no load average, when more than 0.9 of the CPUs were busy as it
// started; the release tier is held at any load. On a host of the kind budgets.yaml
// names the budget is the tier's; on a release session it is the tier's -session row where there is one; on
// any other host, and on a hosted runner (GITHUB_ACTIONS set, whatever its kind), none applies.
func held(ctx context.Context, tier, since, load string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile("budgets.yaml")
	if err != nil {
		fmt.Fprintf(stderr, "gates: %v\n", err)
		return exitRed
	}
	kind, _, err := hostKind(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "gates: %v\n", err)
		return exitRed
	}
	host := ""
	if m := hostLine.FindSubmatch(data); m != nil {
		host = strings.TrimSpace(string(m[1]))
	}
	hasSession := regexp.MustCompile("(?m)^" + regexp.QuoteMeta(tier) + "-session: ").Match(data)
	onRunner := os.Getenv("GITHUB_ACTIONS") != ""
	id := budgetID(kind, host, tier, onRunner, hasSession)
	if id == "" && onRunner {
		fmt.Fprintf(stdout, "%s: no budget on a hosted runner (GITHUB_ACTIONS is set), whose job's timeout holds it\n", tier)
		return exitOK
	}
	if id == "" {
		fmt.Fprintf(stdout, "%s: no budget for this kind of host (%s), so none applies\n", tier, kind)
		return exitOK
	}
	return budget.Run(ctx, budgetArgs(rowExpr, id, tier, since, load), time.Now(), budget.HostLoad, stdout, stderr)
}

// budgetArgs are hatch budget's arguments for tier under the row id. load is what currentLoad gave as the tier
// started: busy/CPUs goes to --busy-before, any other text to --load-before, and "" to neither. The release tier
// is held at any load, so it gets none of them.
func budgetArgs(row, id, tier, since, load string) []string {
	args := []string{"--budgets", "budgets.yaml", "--row", row, "--tier", id, "--since", since}
	if tier == "release" {
		return args
	}
	args = append(args, "--window", "1", "--limit", "15", "--loaded-when", "before",
		"--noun", "the tier", "--excused", "load, not the code", "--busy-share", "0.9")
	switch {
	case strings.Contains(load, "/"):
		args = append(args, "--busy-before", load)
	case load != "":
		args = append(args, "--load-before", load)
	}
	return args
}

// currentLoad is what the budget is told of the machine before a tier: the 1-minute load average on Linux and
// macOS, the busy CPUs as busy/CPUs on Windows, which keeps none, and "" on another system or where the
// read fails.
func currentLoad(ctx context.Context) string {
	_, system, err := hostKind(ctx)
	switch {
	case err != nil:
		return ""
	case system == "windows":
		s, err := budget.BusySample(ctx)
		if err != nil {
			return ""
		}
		return s
	case system != "linux" && system != "darwin":
		return ""
	}
	l, _, err := budget.HostLoad(ctx, 1)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%.2f", l)
}

// sampleLoad prints currentLoad.
func sampleLoad(ctx context.Context, stdout io.Writer) int {
	fmt.Fprintln(stdout, currentLoad(ctx))
	return exitOK
}
