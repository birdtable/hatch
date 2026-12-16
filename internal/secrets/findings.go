package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/birdtable/go-files/appdirs"
	"github.com/birdtable/go-files/confine"
)

// maxNamed is how many findings a refusal names; the rest are counted.
const maxNamed = 20

// hit is the part of one finding of gitleaks's JSON report that a refusal names: the rule and where it fired. The
// report also holds the match and the secret, and this type has no field for either, so neither can be printed.
type hit struct {
	RuleID    string
	File      string
	StartLine int
}

// reportFolder makes a fresh owner-only folder in the account's own temp folder for gitleaks's report, and answers
// its path and the call that removes it. The folder is made by go-files, outside what gitleaks scans.
func reportFolder() (dir string, remove func() error, err error) {
	return freshFolder("hatch-secrets-findings-")
}

// freshFolder is reportFolder's folder, named from prefix.
func freshFolder(prefix string) (dir string, remove func() error, err error) {
	tmp, err := appdirs.Temp("hatch")
	if err != nil {
		return "", nil, fmt.Errorf("the account's temp folder: %w", err)
	}
	base, err := os.OpenRoot(tmp)
	if err != nil {
		return "", nil, fmt.Errorf("the account's temp folder cannot be opened: %w", err)
	}
	folder, name, err := confine.MkdirFresh(base, prefix)
	if err != nil {
		return "", nil, errors.Join(fmt.Errorf("the report folder cannot be made: %w", err), base.Close())
	}
	// Nothing uses the root MkdirFresh answers, and an open handle stops the removal on Windows.
	if err := folder.Close(); err != nil {
		return "", nil, errors.Join(fmt.Errorf("the report folder cannot be closed: %w", err), confine.RemoveAll(base, name), base.Close())
	}
	return filepath.Join(tmp, name), func() error {
		return errors.Join(confine.RemoveAll(base, name), base.Close())
	}, nil
}

// findingsLine names each finding of the JSON report at path by its rule id and file:line, one line, and never a
// matched value. It answers "" when the report cannot be read or holds no finding, so the caller keeps its own reason.
func findingsLine(path string) string {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the report this run named, in a folder it made
	if err != nil {
		return ""
	}
	var found []hit
	if err := json.Unmarshal(raw, &found); err != nil || len(found) == 0 {
		return ""
	}
	var named []string
	for i, h := range found {
		if i == maxNamed {
			named = append(named, fmt.Sprintf("and %d more", len(found)-maxNamed))
			break
		}
		named = append(named, fmt.Sprintf("rule %s at %s:%d", plain(h.RuleID), plain(h.File), h.StartLine))
	}
	return fmt.Sprintf("it found a secret: %d finding(s), named by rule and place, never by value: %s", len(found), strings.Join(named, "; "))
}

// plain is s with each character that is not printable, a newline among them, as ?, so a name in a report cannot
// break the line or move the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}
