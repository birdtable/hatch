package secrets

import "strconv"

// displaySettings are the settings of a repository's own config that change what git log prints, and so what
// gitleaks, the count of commits and the cap's list read from it: a root commit's diff, the commit line, the paths
// of a header, a submodule's change, colour. Every log of a scan forces each to its default, so the scan reads
// no display setting of the repository it scans.
func displaySettings() [][2]string {
	return [][2]string{
		{"log.showRoot", "true"},
		{"log.decorate", "no"},
		{"log.abbrevCommit", "false"},
		{"log.date", "default"},
		{"log.mailmap", "false"},
		{"diff.noprefix", "false"},
		{"diff.mnemonicPrefix", "false"},
		{"diff.srcPrefix", "a/"},
		{"diff.dstPrefix", "b/"},
		{"core.quotePath", "true"},
		{"diff.relative", "false"},
		{"diff.ignoreSubmodules", "none"},
		// A submodule's change is its two commits, never a diff run inside the submodule under its own config.
		{"diff.submodule", "short"},
		// The file git reads a commit's tree and parents from before the commit object: the object is the history.
		{"core.commitGraph", "false"},
		// The same for a multi-pack index, which git reads from the object stores a repository names as alternates.
		{"core.multiPackIndex", "false"},
		// No remote, and no program or address a repository names for one: a missing object is an error, not a fetch.
		{"protocol.allow", "never"},
		{"color.ui", "never"},
		{"color.diff", "never"},
		{"log.showSignature", "false"},
		// Each program a configuration can name, and a read of the scan has no use for.
		{"gpg.program", "false"},
		{"gpg.openpgp.program", "false"},
		{"gpg.ssh.program", "false"},
		{"gpg.x509.program", "false"},
		{"core.fsmonitor", "false"},
		{"core.hooksPath", "/dev/null"},
		{"core.pager", ""},
		{"core.sshCommand", "false"},
		{"credential.helper", ""},
	}
}

// withDisplay is args for a git log of hatch's own, behind a -c for each display setting.
func withDisplay(args []string) []string {
	var out []string
	for _, s := range displaySettings() {
		out = append(out, "-c", s[0]+"="+s[1])
	}
	return append(out, args...)
}

// displayEnv is the same settings for gitleaks's own git, as environment variables, which git reads over the
// repository's config.
func displayEnv() []string {
	all := displaySettings()
	out := []string{"GIT_CONFIG_COUNT=" + strconv.Itoa(len(all))}
	for i, s := range all {
		n := strconv.Itoa(i)
		out = append(out, "GIT_CONFIG_KEY_"+n+"="+s[0], "GIT_CONFIG_VALUE_"+n+"="+s[1])
	}
	return out
}
