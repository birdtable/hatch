package words

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestACommandNotOnEveryImageIsAHit(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		src  string
		want []string
	}{
		"one the Windows image lacks": {"echo x | shasum -a 256\n", []string{"shasum"}},
		"run by another":              {"find . | xargs -0 shasum\nenv A=1 shasum\nexec shasum\n", []string{"shasum", "shasum", "shasum"}},
		"a flag's own word":           {"env -u NAME A=1 sh x.sh\necho | xargs -I {} cat {}\n", nil},
		"asked for, not run":          {"command -v shasum\n", nil},
		"a function of the script":    {"mine() { echo; }\nmine\n", nil},
		"a file":                      {"./tools/mine\n\"$HOME/bin/mine\"\n", nil},
		"a declared tool":             {"gitleaks version\ngo version\n", nil},
		"all three have it":           {"sha256sum x\n[ -f x ] && cat x\n", nil},
	} {
		hits, _, err := scanTemps("a.sh", []byte(tc.src), "gitleaks", "go")
		var got []string
		for _, h := range hits {
			got = append(got, h.text)
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: commands %q, err %v, want %q", name, got, err, tc.want)
		}
	}
}

func TestACommandNamedByAVariableIsNotChecked(t *testing.T) {
	t.Parallel()
	hits, notes, err := scanTemps("Taskfile.yml", []byte("version: '3'\ntasks:\n  a:\n    cmds:\n      - '\"$TOOL\" run'\n      - '{{.GO}} test'\n"))
	if err != nil || len(hits) != 0 || len(notes) != 2 {
		t.Errorf("hits %+v, notes %q, err %v, want two notes and no hit", hits, notes, err)
	}
}

func TestAWordAfterATemplatesElseIsNotTakenForACommand(t *testing.T) {
	t.Parallel()
	hits, notes, err := scanTemps("Taskfile.yml", []byte("version: '3'\ntasks:\n  a:\n    cmds:\n      - 'x={{if .P}}1{{else}}v0.0.0{{end}}'\n"))
	if err != nil || len(hits) != 0 || len(notes) != 1 {
		t.Errorf("hits %+v, notes %q, err %v, want one note and no hit", hits, notes, err)
	}
}

// The list is what every image has, so on each image of the three-system run each command of it is
// found by bash.
func TestTheListedCommandsAreOnThisImage(t *testing.T) {
	t.Parallel()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Log("the list is of the hosted images, so there is nothing to hold it to here")
		return
	}
	out, err := exec.CommandContext(context.Background(), "bash", "--noprofile", "--norc", "-c", "compgen -c").Output()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		found[strings.TrimSuffix(strings.TrimRight(line, "\r\n"), ".exe")] = true
	}
	var missing []string
	for _, c := range commands() {
		if !found[c] {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		t.Errorf("image %s %s lacks %q", os.Getenv("ImageOS"), os.Getenv("ImageVersion"), missing)
	}
}
