package store

import "slices"

// Union adds what is not there yet, and leaves the first list as it was.
func Union(list []string, more ...string) []string {
	list = slices.Clone(list)
	for _, m := range more {
		if !slices.Contains(list, m) {
			list = append(list, m)
		}
	}
	return list
}
