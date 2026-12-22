package leak

import "slices"

// hidden says whether p, a path or a header's name, is a hit of any list the run has, so that no step prints it:
// the shared patterns, and the names list when the run was given one. Every step asks here, whichever list it
// reads against, and each answer is worked out once a run. A list that cannot be read is an error, since which
// paths it would hide is then unknown.
//
// The secrets step prints paths as gitleaks gives them: names runs before it and refuses a range whose path a list
// hits, so it never reaches one.
func (r *runner) hidden(p string) (bool, error) {
	if got, ok := r.hits[p]; ok {
		return got, nil
	}
	if r.lists == nil {
		lists, err := loadClasses(patternsJSON)
		if err != nil {
			return false, err
		}
		if r.namesList != "" {
			names, err := loadNames(r.namesList, r.top)
			if err != nil {
				return false, err
			}
			lists = slices.Concat(lists, names)
		}
		r.lists, r.hits = lists, map[string]bool{}
	}
	found, err := scan(r.lists, p)
	if err != nil {
		return false, err
	}
	r.hits[p] = len(found) > 0
	return r.hits[p], nil
}
