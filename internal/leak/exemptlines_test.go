package leak

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// The name of the list, spelled out so these tests state the file's name and not the code's constant for it.
const emailLines = ".hatch-exempt-email"

// The address is joined at run time so this file holds none of what the check refuses.
func anAddress() string { return "jo" + "@" + "arrowmail.io" }

// sumOf is the sha256 of a line, in lower-case hex, as an entry of the list holds it.
func sumOf(line string) string {
	s := sha256.Sum256([]byte(line))
	return hex.EncodeToString(s[:])
}

// licence is a file of three lines, the second holding an address: the shape of a bundled licence text.
func licence(addr string) (text, line string) {
	line = "Copyright (c) 1995 " + addr + " and others"
	return "Licence text\n" + line + "\nend\n", line
}

// A line the list names, by its sha256 and its path, passes the email check in that file, and the report says an
// entry allowed it.
//
// What it costs when this fails: verbatim licence text with an author's address cannot be pushed at all.
func TestAListedLineWithAnAddressPasses(t *testing.T) {
	t.Parallel()
	text, line := licence(anAddress())
	base := map[string]string{emailLines: sumOf(line) + " NOTICES.md\n"}
	dir, refs := exemptRepo(t, base, map[string]string{"NOTICES.md": text})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	// The run ends at the secrets step, which this repository has no pin for: public-text and names are what is read.
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Fatalf("a listed line must pass public-text and names: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if !strings.Contains(lineOf(out, "public-text ok"), emailLines) {
		t.Errorf("the public-text line must say the list allowed a line:\n%s", out)
	}
	if strings.Contains(out+errb, anAddress()) {
		t.Errorf("the run printed the address:\n%s%s", out, errb)
	}
}

// The same line in a file the list does not name for it is refused.
//
// What it costs when this fails: one allowed line allows its text anywhere in the repository.
func TestAListedLineInAnotherFileIsRefused(t *testing.T) {
	t.Parallel()
	text, line := licence(anAddress())
	base := map[string]string{emailLines: sumOf(line) + " NOTICES.md\n"}
	dir, refs := exemptRepo(t, base, map[string]string{"NOTICES.md": text, "docs/other.md": text})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "docs/other.md, line 2: an email address") {
		t.Fatalf("the line in another file must be refused: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(errb, "NOTICES.md, line") {
		t.Errorf("the named file's line was refused:\n%s", errb)
	}
}

// A listed line with one byte changed is refused, and so is a listed line with a byte added at its end.
//
// What it costs when this fails: an allowed line stands for any text that starts like it.
func TestAListedLineWithAByteChangedIsRefused(t *testing.T) {
	t.Parallel()
	_, line := licence(anAddress())
	base := map[string]string{emailLines: sumOf(line) + " NOTICES.md\n"}
	for name, changed := range map[string]string{
		"a letter changed": strings.Replace(line, "1995", "1996", 1),
		"a byte added":     line + ".",
		"another address":  strings.Replace(line, "jo@", "ja@", 1),
	} {
		dir, refs := exemptRepo(t, base, map[string]string{"NOTICES.md": "Licence text\n" + changed + "\nend\n"})
		code, out, errb := stepped(t, dir, []string{"public-text", "names"}, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
		if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "NOTICES.md, line 2: an email address") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}

// A listed line that also holds a name on the private list, or another class public-text reads, is still refused:
// the list relaxes the email check and no other.
//
// What it costs when this fails: an allowed address line is a hole through which a name or a decision id passes.
func TestAListedLineKeepsEveryOtherCheck(t *testing.T) {
	t.Parallel()
	for name, extra := range map[string]string{
		"a name on the list": " " + private,
		"a decision id":      " " + decision,
	} {
		line := "Copyright " + anAddress() + extra
		base := map[string]string{emailLines: sumOf(line) + " NOTICES.md\n"}
		dir, refs := exemptRepo(t, base, map[string]string{"NOTICES.md": "x\n" + line + "\n"})
		code, out, errb := stepped(t, dir, []string{"public-text", "names"}, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
		if code != 1 || (!strings.Contains(out, "public-text refused") && !strings.Contains(out, "names refused")) {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
		if strings.Contains(out+errb, private) || strings.Contains(out+errb, decision) {
			t.Errorf("%s: the refusal printed what it found:\n%s%s", name, out, errb)
		}
	}
	// With the address allowed, a name alone is what the names step refuses, so the refusal is the names step's.
	line := "Copyright " + anAddress() + " " + private
	base := map[string]string{emailLines: sumOf(line) + " NOTICES.md\n"}
	dir, refs := exemptRepo(t, base, map[string]string{"NOTICES.md": "x\n" + line + "\n"})
	code, out, errb := stepped(t, dir, []string{"public-text", "names"}, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names refused") || !strings.Contains(errb, "NOTICES.md, line 2: a name on the private list") {
		t.Errorf("a name on an allowed line is the names step's refusal: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A listed line that also holds a secret is still refused, by the secrets step.
//
// What it costs when this fails: an allowed address line is a hole through which a key passes.
func TestAListedLineWithASecretIsRefused(t *testing.T) {
	t.Parallel()
	line := "api_key = \"" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU" + "\" # " + anAddress()
	// The base's list allows the line, so it reaches the secrets step, which builds the gitleaks the base pins.
	dir, refs := exemptRepo(t, map[string]string{emailLines: sumOf(line) + " conf.txt\n", "tools/gitleaks.mod": string(ownMod), "tools/gitleaks.sum": string(ownSum)}, map[string]string{"conf.txt": line + "\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
	if code != 1 || !strings.Contains(out, "public-text ok") || !strings.Contains(out, "secrets refused") {
		t.Errorf("a key on an allowed line must reach the secrets step and be refused: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A list with an entry that is not a path and 64 hex digits is exit 2, never a pass, whether the base ref holds it
// or the push adds it.
//
// What it costs when this fails: a list nobody can read is taken as allowing what it might name.
func TestAMalformedLineEntryIsExit2(t *testing.T) {
	t.Parallel()
	good := strings.Repeat("0", 64)
	text, line := licence(anAddress())
	for name, list := range map[string]string{
		"a short sum":                good[:63] + " NOTICES.md\n",
		"a long sum":                 good + "0 NOTICES.md\n",
		"a sha1 length":              good[:40] + " NOTICES.md\n",
		"upper-case hex":             strings.ToUpper(sumOf(line)) + " NOTICES.md\n",
		"not hex":                    strings.Repeat("g", 64) + " NOTICES.md\n",
		"no path":                    sumOf(line) + "\n",
		"a glob":                     sumOf(line) + " *.md\n",
		"a dot-dot":                  sumOf(line) + " ../NOTICES.md\n",
		"a leading slash":            sumOf(line) + " /NOTICES.md\n",
		"the pair twice":             sumOf(line) + " NOTICES.md\n" + sumOf(line) + " NOTICES.md\n",
		"a good entry and a bad one": sumOf(line) + " NOTICES.md\nnonsense\n",
	} {
		// Every shape is refused by the parser; one goes through the whole check, from the base and from the push.
		if _, err := parseLineEntries(list); err == nil {
			t.Errorf("%s: parsed, want refused", name)
		}
		if name != "a short sum" {
			continue
		}
		dir, refs := exemptRepo(t, map[string]string{emailLines: list}, map[string]string{"NOTICES.md": text})
		code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
		if code != 2 || strings.Contains(out, "public-text ok") || !strings.Contains(errb, emailLines) {
			t.Errorf("base, %s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
		dir, refs = exemptRepo(t, nil, map[string]string{"NOTICES.md": text, emailLines: list})
		code, out, errb = leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
		if code != 2 || strings.Contains(out, "public-text ok") || !strings.Contains(errb, emailLines) {
			t.Errorf("pushed, %s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}

// An entry the push itself adds allows nothing in that push: the list is read at the base ref alone, so a push
// that adds an address to .hatch-exempt-email together with text that uses it is refused, and the same entry already
// on the base ref passes (TestAListedLineWithAnAddressPasses).
//
// What it costs when this fails: a push allows its own address lines in the same push that adds them.
func TestAPushedLineEntryAllowsNothingInItsOwnPush(t *testing.T) {
	t.Parallel()
	text, line := licence(anAddress())
	dir, refs := exemptRepo(t, nil, map[string]string{"NOTICES.md": text, emailLines: sumOf(line) + " NOTICES.md\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || strings.Contains(out, "public-text ok") {
		t.Fatalf("a pushed entry must allow nothing in its own push: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, anAddress()) {
		t.Errorf("the run printed the address:\n%s%s", out, errb)
	}
}
