package tools

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// pin is what the pins file holds for one release tool on one system: the
// archive it is fetched as, the sha256 of that archive, the one file in it
// that is the program, and the sha256 of that file. A raw pin's download is
// the program itself, so it has no Archive and no Member.
type pin struct {
	URL     *url.URL
	Raw     bool
	Archive string
	Member  string
	SHA256  string
}

// sha256Hex is the one form a pinned sha256 takes: 64 lowercase hex digits.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// idForm is the form of a tool id: a plain file name, so the program is
// placed in the bin folder and nowhere else.
var idForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// platformForm is the form of --platform: goos/goarch, as Go names them.
var platformForm = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)

// pinsFile is the part of the pins file hatch reads: its tools list. Every
// other top-level key, and every key of a row besides id, from and platforms,
// is the caller's own and is not read.
type pinsFile struct {
	Tools []struct {
		ID        string               `yaml:"id"`
		From      string               `yaml:"from"`
		Platforms map[string]yaml.Node `yaml:"platforms"`
	} `yaml:"tools"`
}

// platformPin is one system's entry of a release row: url, archive, member
// and sha256, or raw, url and sha256.
type platformPin struct {
	URL     string `yaml:"url"`
	Raw     bool   `yaml:"raw"`
	Archive string `yaml:"archive"`
	Member  string `yaml:"member"`
	SHA256  string `yaml:"sha256"`
}

// errPins is a pins file that cannot be read as one: no run of it is green.
var errPins = errors.New("the pins file cannot be read")

// pinSet is a pins file read: its name, as the caller gave it, and its rows by id.
type pinSet struct {
	name string
	f    pinsFile
	byID map[string]int
}

// readPins parses the pins file's text. A file that is not YAML, whose tools
// are not a list of rows, or that has two rows of one id, is errPins.
func readPins(data []byte, name string) (*pinSet, error) {
	s := &pinSet{name: name, byID: map[string]int{}}
	if err := yaml.Unmarshal(data, &s.f); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", errPins, name, err)
	}
	for i, t := range s.f.Tools {
		if _, twice := s.byID[t.ID]; twice {
			return nil, fmt.Errorf("%w: %s has two rows for %q", errPins, name, t.ID)
		}
		s.byID[t.ID] = i
	}
	return s, nil
}

// pinFor is the pin of the release tool id on platform, or why there is
// none: no row, a row that is not from: release, no entry for platform, or an
// entry that is not exactly url, archive, member and sha256 (or raw: true, url
// and sha256), each well formed.
// A pin is never filled in: what the file does not pin is refused.
func (s *pinSet) pinFor(id, platform string) (pin, error) {
	name := s.name
	i, ok := s.byID[id]
	if !ok {
		return pin{}, fmt.Errorf("%s has no row for %s, so nothing pins it", name, id)
	}
	row := s.f.Tools[i]
	if row.From != "release" {
		return pin{}, fmt.Errorf("%s's row for %s does not say from: release, so it pins no release program", name, id)
	}
	node, ok := row.Platforms[platform]
	if !ok {
		return pin{}, fmt.Errorf("%s pins no program of %s for %s", name, id, platform)
	}
	var p platformPin
	if err := decodeKnown(&node, &p); err != nil {
		return pin{}, fmt.Errorf("%s's pin of %s for %s is not exactly url, archive, member and sha256, or raw, url and sha256: %v", name, id, platform, err)
	}
	// A raw pin is refused for the key itself, an empty one too, so the keys are read as written.
	var keys map[string]yaml.Node
	if err := node.Decode(&keys); err != nil {
		return pin{}, fmt.Errorf("%s's pin of %s for %s is not a mapping: %v", name, id, platform, err)
	}
	_, archive := keys["archive"]
	_, member := keys["member"]
	if p.Raw && (archive || member) {
		return pin{}, fmt.Errorf("%s's pin of %s for %s says raw: true, so it has url and sha256 alone: archive and member are refused", name, id, platform)
	}
	return checkPin(p, name, id, platform)
}

// decodeKnown decodes node into v, refusing a key v has no field for.
func decodeKnown(node *yaml.Node, v any) error {
	out, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(out)))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// checkPin holds each field of p to its form. The url is https, parses, and
// carries no userinfo, which would be a credential in the repository; it is
// never printed whole. The member is a clean, relative, slash-separated
// path with no .. in it, so it names one file inside the archive and is
// matched by exact name. A raw pin has no member, and its url may end in
// anything: what the download is comes from raw, never from the name.
func checkPin(p platformPin, name, id, platform string) (pin, error) {
	where := fmt.Sprintf("%s's pin of %s for %s", name, id, platform)
	u, err := url.Parse(p.URL)
	switch {
	case p.Raw && (p.URL == "" || p.SHA256 == ""):
		return pin{}, fmt.Errorf("%s is not complete: a raw pin requires url and sha256", where)
	case !p.Raw && (p.URL == "" || p.Archive == "" || p.Member == "" || p.SHA256 == ""):
		return pin{}, fmt.Errorf("%s is not complete: url, archive, member and sha256 are each required", where)
	case err != nil:
		return pin{}, fmt.Errorf("%s has a url that does not parse", where)
	case u.User != nil:
		return pin{}, fmt.Errorf("%s has a url with userinfo, which is refused: keep credentials out of the pins", where)
	case u.Scheme != "https" || u.Host == "":
		return pin{}, fmt.Errorf("%s has a url that is not https: %s", where, shown(u))
	case !p.Raw && !sha256Hex.MatchString(p.Archive):
		return pin{}, fmt.Errorf("%s has an archive sha256 that is not 64 lowercase hex digits", where)
	case !sha256Hex.MatchString(p.SHA256):
		return pin{}, fmt.Errorf("%s has a sha256 that is not 64 lowercase hex digits", where)
	case !p.Raw && !localMember(p.Member):
		return pin{}, fmt.Errorf("%s has a member that is not a clean relative path inside the archive: %q", where, p.Member)
	case !p.Raw && archiveKind(u) == "":
		return pin{}, fmt.Errorf("%s has a url that is neither a .tar.gz nor a .zip, and does not say raw: true: %s", where, shown(u))
	}
	return pin{URL: u, Raw: p.Raw, Archive: p.Archive, Member: p.Member, SHA256: p.SHA256}, nil
}

// localMember is whether m names a file inside an archive and nothing else:
// slash-separated, clean, relative, with no .. element, no backslash and no
// drive or volume.
func localMember(m string) bool {
	if m == "" || strings.ContainsAny(m, `\:`) || strings.HasPrefix(m, "/") || path.Clean(m) != m {
		return false
	}
	for e := range strings.SplitSeq(m, "/") {
		if e == ".." || e == "." {
			return false
		}
	}
	return true
}

// archiveKind is the form of the archive u names, read from its path alone
// (a query or fragment never decides it): "tar.gz", "zip", or "".
func archiveKind(u *url.URL) string {
	switch {
	case strings.HasSuffix(u.Path, ".tar.gz"):
		return "tar.gz"
	case strings.HasSuffix(u.Path, ".zip"):
		return "zip"
	}
	return ""
}

// shown is u as hatch prints it: its scheme, host and path alone. The
// userinfo, the query and the fragment are never printed, since a token can
// ride in any of them (a release's redirect to a signed storage url carries
// its signature in the query), so none reaches a log.
func shown(u *url.URL) string {
	c := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}
	return c.String()
}
