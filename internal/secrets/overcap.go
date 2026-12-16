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
// level and exits 0. It is at most the files gitleaks skips, never fewer: gitleaks measures the added text of a
// file, which is never more than its blob. A blob git names as over the cap and no listed path holds is
// named by its id. capMB 0 skips none.
func overCap(ctx context.Context, g gitrun.Git, top, attrs string, scope []string, capMB int) ([]skippedFile, error) {
	if capMB <= 0 {
		return nil, nil
	}
	g.MaxOutput = maxOutput
	omitted, err := omittedBlobs(ctx, g, top, scope, capMB)
	if err != nil || len(omitted) == 0 {
		return nil, err
	}
	out, err := pathsOfBlobs(ctx, g, top, attrs, scope, omitted)
	if err != nil {
		return nil, err
	}
	sizes := map[string]int64{}
	for i := range out {
		size, ok := sizes[out[i].blob]
		if !ok {
			if size, err = g.Size(ctx, top, out[i].blob); err != nil {
				return nil, fmt.Errorf("git could not read the size of %s: %w", out[i].path, gitrun.Bare(err))
			}
			sizes[out[i].blob] = size
		}
		out[i].size = size
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].path != out[b].path {
			return out[a].path < out[b].path
		}
		return out[a].blob < out[b].blob
	})
	return out, nil
}

// omittedBlobs is the id of each blob of scope that is at least overCapBytes(capMB), as git's own size filter
// leaves it out.
func omittedBlobs(ctx context.Context, g gitrun.Git, top string, scope []string, capMB int) (map[string]bool, error) {
	limit := fmt.Sprintf("--filter=blob:limit=%d", overCapBytes(capMB))
	res, err := g.Run(ctx, top, append([]string{"rev-list", "--objects", limit, "--filter-print-omitted"}, scope...)...)
	if err != nil {
		return nil, fmt.Errorf("git could not list the files over the cap: %w", gitrun.Bare(err))
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("git could not list the files over the cap (exit %d)", res.Code)
	}
	omitted := map[string]bool{}
	for line := range strings.SplitSeq(string(res.Stdout), "\n") {
		if id, ok := strings.CutPrefix(line, "~"); ok && id != "" {
			omitted[id] = true
		}
	}
	return omitted, nil
}

// pathsOfBlobs names each blob of omitted by the path a commit of scope leaves it at, a merge against its first
// parent as gitleaks reads it, and by its id where no path holds it.
func pathsOfBlobs(ctx context.Context, g gitrun.Git, top, attrs string, scope []string, omitted map[string]bool) ([]skippedFile, error) {
	args := append([]string{"--attr-source=" + attrs, "log", "--no-show-signature", mergeDiffs, noRenames, "--raw", "--no-abbrev", "-z", "--format="}, scope...)
	res, err := g.Run(ctx, top, args...)
	if err != nil {
		return nil, fmt.Errorf("git could not list the paths over the cap: %w", gitrun.Bare(err))
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("git could not list the paths over the cap (exit %d)", res.Code)
	}
	var out []skippedFile
	named := map[string]bool{}
	fields := strings.Split(string(res.Stdout), "\x00")
	for i := 0; i+1 < len(fields); i++ {
		meta := strings.Fields(strings.Trim(fields[i], "\n"))
		if len(meta) != 5 || !strings.HasPrefix(meta[0], ":") {
			continue
		}
		p := strings.Trim(fields[i+1], "\n")
		i++
		if blob := meta[3]; omitted[blob] {
			out = append(out, skippedFile{path: p, blob: blob})
			named[blob] = true
		}
	}
	for blob := range omitted {
		if !named[blob] {
			out = append(out, skippedFile{path: "(blob " + blob + ")", blob: blob})
		}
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
		fmt.Fprintf(&b, "hatch secrets: skipped, not read by gitleaks: %s, %d bytes, over the cap of %d MB\n", f.path, f.size, capMB)
	}
	fmt.Fprintf(&b, "hatch secrets: %d files over the cap went unread: raise --max-target-megabytes, or 0 for no cap, to read them\n", len(files))
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
