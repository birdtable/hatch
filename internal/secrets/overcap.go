package secrets

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// DefaultMaxTargetMegabytes is the cap of --max-target-megabytes when the caller names none: a file of more
// than this many megabytes is not read by gitleaks, and hatch names it. 0 is no cap.
const DefaultMaxTargetMegabytes = 10

// maxCap bounds the flag so the byte count below cannot overflow.
const maxCap = 1 << 20

// skippedFile is one file of the scan that gitleaks does not read for its size.
type skippedFile struct {
	path string
	blob string
	size int64
}

// overCapBytes is the size from which gitleaks v8.30.1 skips a file of a history scan. It cuts a fragment's
// size in decimal megabytes to a whole number before it compares it with the cap (detect/detect.go), so a file
// of 1.9 MB is read at a cap of 1 and one of 2.0 MB is not.
func overCapBytes(capMB int) int64 { return (int64(capMB) + 1) * 1_000_000 }

// overCap lists every file, as each commit of scope leaves it, whose blob is at least overCapBytes(capMB): the
// files gitleaks skips with --max-target-megabytes, in a history scan where it says nothing of it at its default
// level and exits 0. It reads the blobs the scanned diff adds, as `git log -p --no-renames` prints them, and not
// git's list of new objects: a copy of a blob the base holds, or a file restored after a change, is added text
// that gitleaks skips for its size, though no object of it is new. It is at most the files gitleaks skips, never
// fewer: gitleaks measures the added text of a file, which is never more than its blob. capMB 0 skips none.
func overCap(ctx context.Context, g gitrun.Git, top, attrs string, scope []string, capMB int) ([]skippedFile, error) {
	if capMB <= 0 {
		return nil, nil
	}
	g.MaxOutput = maxOutput
	added, err := addedBlobs(ctx, g, top, attrs, scope)
	if err != nil || len(added) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(added))
	seen := map[string]bool{}
	for _, f := range added {
		if !seen[f.blob] {
			seen[f.blob] = true
			ids = append(ids, f.blob)
		}
	}
	sizes, err := g.Sizes(ctx, top, ids)
	if err != nil {
		return nil, fmt.Errorf("git could not read the sizes of the files in the scan: %w", gitrun.Bare(err))
	}
	var out []skippedFile
	for _, f := range added {
		if f.size = sizes[f.blob]; f.size >= overCapBytes(capMB) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].path != out[b].path {
			return out[a].path < out[b].path
		}
		return out[a].blob < out[b].blob
	})
	return out, nil
}

// addedBlobs is each file of scope that a commit adds or changes, by the path and the blob the commit leaves, a
// merge against its first parent as gitleaks reads it. A path and a blob a second commit leaves again is listed once.
func addedBlobs(ctx context.Context, g gitrun.Git, top, attrs string, scope []string) ([]skippedFile, error) {
	args := append([]string{"--attr-source=" + attrs, "log", "--no-show-signature", allSubmodules, mergeDiffs, noRenames, "--raw", "--no-abbrev", "-z", "--format="}, scope...)
	res, err := g.Run(ctx, top, withDisplay(args)...)
	if err != nil {
		return nil, fmt.Errorf("git could not list the files in the scan: %w", gitrun.Bare(err))
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("git could not list the files in the scan (exit %d)", res.Code)
	}
	var out []skippedFile
	seen := map[skippedFile]bool{}
	fields := strings.Split(string(res.Stdout), "\x00")
	for i := 0; i+1 < len(fields); i++ {
		meta := strings.Fields(strings.Trim(fields[i], "\n"))
		if len(meta) != 5 || !strings.HasPrefix(meta[0], ":") {
			continue
		}
		f := skippedFile{path: fields[i+1], blob: meta[3]}
		i++
		if meta[4] == "D" || meta[1] == "160000" || strings.Trim(f.blob, "0") == "" || seen[f] {
			continue // a deletion adds no text, and a submodule's commit id is no object of this repository
		}
		seen[f] = true
		out = append(out, f)
	}
	return out, nil
}

// reportSkipped prints each skipped file with its size on w, one line each, and a last line with the cap. An error
// is a write that failed.
func reportSkipped(w io.Writer, files []skippedFile, capMB int) error {
	if len(files) == 0 {
		return nil
	}
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "hatch secrets: skipped, not read by gitleaks: %q, %d bytes, over the cap of %d MB\n", f.path, f.size, capMB)
	}
	fmt.Fprintf(&b, "hatch secrets: %d files over the cap went unread: raise --max-target-megabytes, or 0 for no cap, to read them\n", len(files))
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
