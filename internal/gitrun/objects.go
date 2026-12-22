package gitrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Objects is the stored bytes of each object of ids in dir, every one of the type kind ("commit" or "tag"), in their
// order, read by cat-file --batch in as few runs as keep each under the output cap: the ids go on stdin, and no
// replace ref is followed. An object git does not have, one of another type, one past the cap and an answer short of
// what was asked are each an error.
func (g Git) Objects(ctx context.Context, dir, kind string, ids []string) ([][]byte, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	sizes, err := g.Sizes(ctx, dir, ids)
	if err != nil {
		return nil, fmt.Errorf("the %ss cannot be sized: %w", kind, Bare(err))
	}
	// What a batch prints for one object past its bytes: its id, its type, its size and two newlines.
	const around = 100
	objs := make([][]byte, 0, len(ids))
	for start := 0; start < len(ids); {
		end, total := start, int64(0)
		for end < len(ids) && total+sizes[ids[end]]+around <= int64(g.MaxOutput) {
			total += sizes[ids[end]] + around
			end++
		}
		if end == start {
			return nil, fmt.Errorf("%s %s is past the cap, so it cannot be read", kind, ids[start])
		}
		res, err := g.RunInput(ctx, dir, strings.NewReader(strings.Join(ids[start:end], "\n")+"\n"), "cat-file", "--batch")
		if err != nil {
			return nil, fmt.Errorf("the %ss cannot be read: %w", kind, Bare(err))
		}
		if res.Code != 0 {
			return nil, fmt.Errorf("git cat-file --batch exited %d", res.Code)
		}
		got, err := batched(res.Stdout, kind, ids[start:end])
		if err != nil {
			return nil, err
		}
		objs = append(objs, got...)
		start = end
	}
	return objs, nil
}

// batched reads what cat-file --batch printed for the objects of ids: for each, a line of its id, its type, which is
// to be kind, and its size, then its bytes and a newline, and nothing after the last.
func batched(out []byte, kind string, ids []string) ([][]byte, error) {
	short := errors.New("git cat-file --batch did not print the " + kind + "s it was asked for")
	objs := make([][]byte, 0, len(ids))
	for _, id := range ids {
		line, rest, ok := bytes.Cut(out, []byte("\n"))
		num, is := strings.CutPrefix(string(line), id+" "+kind+" ")
		size, err := strconv.Atoi(num)
		if !ok || !is || err != nil || size < 0 || size >= len(rest) || rest[size] != '\n' {
			return nil, short
		}
		objs = append(objs, rest[:size])
		out = rest[size+1:]
	}
	if len(out) > 0 {
		return nil, short
	}
	return objs, nil
}
