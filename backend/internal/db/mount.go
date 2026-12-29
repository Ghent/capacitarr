package db

import "strings"

// BestMount returns the mount that holds itemPath: the most specific one, matched
// by whole directory names, so /media/tv2 is not on /media/tv and an item on a
// nested mount belongs to that mount only. It returns false if none matches.
//
// The engine and every other place that assigns an item to a disk group must use
// this function, so that they agree on the group and its mode.
func BestMount(itemPath string, mounts []string) (string, bool) {
	if itemPath == "" {
		return "", false
	}
	target := cleanMountPath(itemPath) + "/"
	best, bestLen := "", -1
	for _, mount := range mounts {
		clean := cleanMountPath(mount)
		if len(clean) > bestLen && strings.HasPrefix(target, clean+"/") {
			best, bestLen = mount, len(clean)
		}
	}
	return best, bestLen >= 0
}

// cleanMountPath uses forward slashes, because *arr services on Windows report
// backslash paths, and drops trailing ones. The root mount "/" becomes "".
func cleanMountPath(p string) string {
	return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
}
