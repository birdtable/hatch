package budget

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// decimalRow reads a key, a colon, a space and a number, whole or decimal, as a caller's row may now.
const decimalRow = `^(?P<id>[a-z-]+): (?P<limit>[0-9.]+)$`

// decimalCPURow reads the CPU row beside it, a whole number as before.
const decimalCPURow = `^(?P<id>[a-z-]+)-cpu: (?P<limit>[0-9]+)$`

// A wall row of 0.1 under --cpu puts the hang guard at 1 s, ten times it: a child that sleeps is
// killed there and the tier fails as hung, through the real guard and not the hangAfter seam.
func TestADecimalWallRowPutsTheHangGuardAtTenTimesIt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "any-name.yaml")
	if err := os.WriteFile(p, []byte("tenth: 0.1\ntenth-cpu: 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	args := append([]string{"--cpu", "--cpu-row", decimalCPURow, "--budgets", p, "--row", decimalRow, "--tier", "tenth",
		"--since", strconv.FormatInt(now.Unix(), 10)}, helper("hang")...)
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, now, fixed(50), &out, &errb)
	if code != exitFailed || !strings.Contains(errb.String(), "hatch budget: tenth: hung: still running at 1s, which is 10 times its wall limit, and its tree was killed") ||
		strings.Contains(out.String(), "used") {
		t.Fatalf("got %d, out %q, err %q", code, out.String(), errb.String())
	}
}

// A decimal row reads as its number, and a tier is judged against it.
func TestADecimalWallRowIsTheLimit(t *testing.T) {
	row := regexp.MustCompile("(?m)" + decimalRow)
	if n, ok := Limit([]byte("tier: 0.1\nother: 2.5\n"), row, "other"); !ok || n != 2.5 {
		t.Fatalf("got %g %v", n, ok)
	}
	p := filepath.Join(t.TempDir(), "any-name.yaml")
	if err := os.WriteFile(p, []byte("half: 0.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	var out, errb bytes.Buffer
	code := Run(context.Background(), []string{"--budgets", p, "--row", decimalRow, "--tier", "half", "--since", strconv.FormatInt(now.Unix()-1, 10)}, now, fixed(0), &out, &errb)
	if code != exitFailed || out.String() != "budget: half took 1 s of 0.5 s\n" || errb.String() != "hatch budget: half is over its budget\n" {
		t.Fatalf("got %d, out %q, err %q", code, out.String(), errb.String())
	}
}

// A wall row of NaN, an infinity or a negative number is no single limit, refused as an unreadable row is.
func TestAWallRowOfNaNAnInfinityOrANegativeNumberIsRefused(t *testing.T) {
	const wordRow = `^(?P<id>[a-z-]+): (?P<limit>\S+)$`
	word := regexp.MustCompile("(?m)" + wordRow)
	for _, limit := range []string{"NaN", "nan", "Inf", "+Inf", "-Inf", "infinity", "-Infinity", "-1", "-0.5", "1e400", "ten"} {
		data := []byte("tier: " + limit + "\n")
		if n, ok := Limit(data, word, "tier"); ok {
			t.Errorf("a row of %s read as the limit %g", limit, n)
		}
		p := filepath.Join(t.TempDir(), "any-name.yaml")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		code := Run(context.Background(), []string{"--budgets", p, "--row", wordRow, "--tier", "tier", "--since", "1"}, time.Unix(2, 0), fixed(0), &out, &errb)
		if code != exitFailed || out.String() != "" || errb.String() != "hatch budget: "+p+" has no single limit for tier\n" {
			t.Errorf("a row of %s: got %d, out %q, err %q", limit, code, out.String(), errb.String())
		}
	}
}

// Every budgets file that reads today reads the same: each whole-number row of hatch's own budgets.yaml,
// read by the gates' own row expressions, and of the rows' fixtures gives the number Atoi gave, and the
// lines of a verdict on it are the bytes the int form printed.
func TestEveryWholeNumberRowReadsAsBeforeByteForByte(t *testing.T) {
	own, err := os.ReadFile(filepath.Join("..", "..", "budgets.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	files := []struct {
		name, data, row string
	}{
		{"budgets.yaml", string(own), `^(?P<id>[a-z-]+): (?P<limit>[0-9]+)$`},
		{"budgets.yaml, CPU rows", string(own), `^(?P<id>[a-z-]+)-cpu: (?P<limit>[0-9]+)$`},
		{"the wall fixture", budgets, gateRow},
		{"the CPU fixture", cpuBudgets, gateRow},
		{"the CPU fixture, CPU rows", cpuBudgets, cpuRow},
	}
	read := 0
	for _, f := range files {
		row := regexp.MustCompile("(?m)" + f.row)
		iid, ilim := row.SubexpIndex("id"), row.SubexpIndex("limit")
		seen := map[string]int{}
		for _, m := range row.FindAllStringSubmatch(f.data, -1) {
			seen[m[iid]]++
		}
		for _, m := range row.FindAllStringSubmatch(f.data, -1) {
			id := m[iid]
			want, werr := strconv.Atoi(m[ilim])
			got, ok := Limit([]byte(f.data), row, id)
			if wantOK := werr == nil && seen[id] == 1; ok != wantOK || (ok && got != float64(want)) {
				t.Errorf("%s, %s: read %g %v, the int form %d %v", f.name, id, got, ok, want, wantOK)
				continue
			}
			if !ok {
				continue
			}
			read++
			for _, took := range []int{0, want, want + 1} {
				p := filepath.Join(t.TempDir(), "any-name.yaml")
				if err := os.WriteFile(p, []byte(f.data), 0o644); err != nil {
					t.Fatal(err)
				}
				now := time.Unix(1_000_000, 0)
				var out, errb bytes.Buffer
				code := Run(context.Background(), []string{"--budgets", p, "--row", f.row, "--tier", id, "--since", strconv.Itoa(int(now.Unix()) - took)}, now, fixed(0), &out, &errb)
				wantOut := fmt.Sprintf("budget: %s took %d s of %d s\n", id, took, want)
				wantCode, wantErr := exitDone, ""
				if took > want {
					wantCode, wantErr = exitFailed, fmt.Sprintf("hatch budget: %s is over its budget\n", id)
				}
				if code != wantCode || out.String() != wantOut || errb.String() != wantErr {
					t.Errorf("%s, %s, took %d: got %d, out %q, err %q; want %d, %q, %q", f.name, id, took, code, out.String(), errb.String(), wantCode, wantOut, wantErr)
				}
			}
		}
	}
	if read < 10 {
		t.Fatalf("read %d rows, want every row of the files, at least 10", read)
	}
}

// The CPU row is unchanged: it reads a whole number only, so a decimal CPU row is no single CPU limit.
func TestACPURowStaysAWholeNumber(t *testing.T) {
	const wordCPURow = `^(?P<id>[a-z-]+)-cpu: (?P<limit>\S+)$`
	p := filepath.Join(t.TempDir(), "any-name.yaml")
	if err := os.WriteFile(p, []byte("tier: 5\ntier-cpu: 1.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	args := append([]string{"--cpu", "--cpu-row", wordCPURow, "--budgets", p, "--row", decimalRow, "--tier", "tier",
		"--since", strconv.FormatInt(now.Unix(), 10)}, helper("mark", filepath.Join(t.TempDir(), "m"))...)
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, now, fixed(0), &out, &errb)
	if code != exitFailed || !strings.Contains(errb.String(), "has no single CPU limit for tier") {
		t.Fatalf("got %d, out %q, err %q", code, out.String(), errb.String())
	}
}
