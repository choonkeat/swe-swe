package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// File names for "@" in the homepage's Assistant box, before a session exists.
// In a session agent-chat answers "@" itself, from the folder it runs in; the
// matching, order and limits here are the same (its bfsFilepathCollect and
// fuzzyScorePath).

const (
	fileCandidateCap = 500   // matches collected before the walk stops
	fileResultLimit  = 50    // matches returned
	fileVisitCap     = 20000 // folder entries read before the walk stops
)

// fileCompletions lists files of root that match query, best first. The paths
// are absolute, so one stays right when another repo is picked before Send. A
// query may be absolute too. Nothing outside root is ever listed.
func fileCompletions(root, query string) []autocompleteItem {
	items := []autocompleteItem{}
	root = filepath.Clean(root)
	if r := sharedRootOf(root); r != "" {
		// The session can replace its own folder with a link that leads out.
		real, err := filepath.EvalSymlinks(root)
		own, err2 := filepath.EvalSymlinks(string(r))
		if err != nil || err2 != nil || !strings.HasPrefix(real, own+"/repo/") {
			return items
		}
	}
	dir, absolute := root, strings.HasPrefix(query, "/")
	if absolute {
		if dir = fileAnchor(root, query); dir == "" {
			return items
		}
	}
	type match struct {
		path                    string
		tier, run, span, length int
	}
	var matches []match
	visited := 0
	for queue := []string{dir}; len(queue) > 0; queue = queue[1:] {
		entries, err := os.ReadDir(queue[0])
		if err != nil {
			continue
		}
		for _, e := range entries {
			visited++
			if visited >= fileVisitCap || len(matches) >= fileCandidateCap {
				queue = queue[:1]
				break
			}
			path := filepath.Join(queue[0], e.Name())
			name := path
			if !absolute {
				name = strings.TrimPrefix(path, root+"/")
			}
			if m := (match{path: path, length: len(name)}); fileMatches(name, query, &m.tier, &m.run, &m.span) {
				matches = append(matches, m)
			}
			if e.IsDir() { // false for a symlink, so the walk stays inside
				queue = append(queue, path)
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		switch {
		case query == "":
			return a.path < b.path
		case a.tier != b.tier:
			return a.tier < b.tier
		case a.run != b.run:
			return a.run > b.run
		case a.span != b.span:
			return a.span < b.span
		case a.length != b.length:
			return a.length < b.length
		}
		return a.path < b.path
	})
	for i := 0; i < len(matches) && i < fileResultLimit; i++ {
		items = append(items, autocompleteItem{V: matches[i].path})
	}
	return items
}

// fileMatches reports whether name holds the letters of query in order, and how
// well: tier 0 when they are together, 1 when not.
func fileMatches(name, query string, tier, run, span *int) bool {
	name, query = strings.ToLower(name), strings.ToLower(query)
	ok, longest, width := fuzzyMetrics(name, query)
	if query != "" && !ok {
		return false
	}
	*tier, *run, *span = 1, longest, width
	if strings.Contains(name, query) {
		*tier, *run, *span = 0, len(query), len(query)
	}
	return true
}

// fileAnchor is the deepest existing folder in an absolute query, or "" when the
// query does not lead into root, also by way of ".." or a symlink. A query that
// is still on its way to root ("/", "/repos/a") starts at root.
func fileAnchor(root, query string) string {
	dir := filepath.Clean(query)
	if strings.HasPrefix(root, dir) {
		return root
	}
	if !strings.HasPrefix(dir, root+"/") {
		return ""
	}
	for dir != root {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			break
		}
		dir = filepath.Dir(dir)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || (real != realRoot && !strings.HasPrefix(real, realRoot+"/")) {
		return ""
	}
	return dir
}
