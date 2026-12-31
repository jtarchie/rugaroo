//go:build rugaroo_prelude

package prelude

import (
	"slices"
	"strconv"
	"strings"
)

// Pathname's lexical methods, as MRI's pathname.rb computes them: a path is taken apart from its end, one name at a time.

// rbPathnameArg is the path Pathname.new is given: a String, or an object with to_path or to_str.
func rbPathnameArg(v any) String {
	if p, ok := v.(PathnameI); ok {
		return p._Pathname().path
	}
	s, ok := rbUnbox(v).(String)
	if !ok {
		if s, ok = rbPathText(v); !ok {
			panic(NewTypeError(Ref(String("Pathname.new requires a String, #to_path or #to_str"))))
		}
	}
	if strings.IndexByte(string(s), 0) >= 0 {
		panic(NewArgumentError(Ref(String("path name contains null byte"))))
	}
	return s
}

// rbPathChop splits path before its last name; ok is false for a path of none ("" or slashes).
func rbPathChop(path string) (pre, base string, ok bool) {
	base = rbBasename(path, "")
	if base == "" || base == "/" {
		return path, "", false
	}
	return path[:strings.LastIndex(path, base)], base, true
}

// rbPathNames is path's names and what stands before the first of them.
func rbPathNames(path string) (prefix string, names []string) {
	for {
		pre, base, ok := rbPathChop(path)
		if !ok {
			slices.Reverse(names)
			return path, names
		}
		path, names = pre, append(names, base)
	}
}

// rbPathPlus is Pathname#+: b under a, each leading ".." of b taking a name off a.
func rbPathPlus(a, b string) string {
	prefix, names := rbPathNames(b)
	if prefix != "" {
		return b
	}
	at := make([]int, len(names)) // where each name starts in b, whose own text is kept
	for i, off := 0, 0; i < len(names); i++ {
		at[i] = off + strings.Index(b[off:], names[i])
		off = at[i] + len(names[i])
	}
	i, found := 0, false
	for {
		for i < len(names) && names[i] == "." {
			i++
		}
		pre, base, ok := rbPathChop(a)
		if !ok {
			break
		}
		a = pre
		if base == "." {
			continue
		}
		if base == ".." || i == len(names) || names[i] != ".." {
			a += base
			break
		}
		i++
	}
	if _, _, found = rbPathChop(a); !found && strings.Contains(rbBasename(a, ""), "/") {
		found = true
		for i < len(names) && names[i] == ".." {
			i++
		}
	}
	switch {
	case i == len(names) && found:
		return a
	case i == len(names):
		return rbDirname(a)
	case found && !strings.HasSuffix(a, "/"):
		return a + "/" + b[at[i]:]
	}
	return a + b[at[i]:]
}

// rbPathPrefixed is names under prefix, what a cleaned path starts with.
func rbPathPrefixed(prefix string, names []string) string {
	rel := strings.Join(names, "/")
	switch {
	case rel == "":
		return rbDirname(prefix)
	case strings.Contains(prefix, "/"):
		if prefix = rbDirname(prefix); !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
	}
	return prefix + rel
}

// rbPathClean is Pathname#cleanpath: "." and ".." resolved, but with links only "." and a ".." at the root, as a name may be a link.
func rbPathClean(path string, links bool) string {
	prefix, all := rbPathNames(path)
	var names []string
	for _, n := range all {
		switch {
		case n == ".":
		case n == ".." && !links && len(names) > 0 && names[len(names)-1] != "..":
			names = names[:len(names)-1]
		case n == ".." && len(names) == 0 && prefix != "":
		default:
			names = append(names, n)
		}
	}
	if !links || len(names) == 0 {
		return rbPathPrefixed(prefix, names)
	}
	last := names[len(names)-1]
	if last != ".." && all[len(all)-1] == "." {
		last = "."
		names = append(names, last)
	}
	if last != "." && last != ".." && strings.HasSuffix(path, "/") {
		return rbPathPrefixed(prefix, names) + "/"
	}
	return rbPathPrefixed(prefix, names)
}

// rbPathRel is dest seen from the directory base.
func rbPathRel(dest, base string) string {
	dest, base = rbPathClean(dest, false), rbPathClean(base, false)
	dp, dn := rbPathNames(dest)
	bp, bn := rbPathNames(base)
	if dp != bp {
		panic(NewArgumentError(Ref(String("different prefix: " + strconv.Quote(dp) + " and " + strconv.Quote(base)))))
	}
	here := func(n string) bool { return n == "." }
	dn, bn = slices.DeleteFunc(dn, here), slices.DeleteFunc(bn, here)
	for len(dn) > 0 && len(bn) > 0 && dn[0] == bn[0] {
		dn, bn = dn[1:], bn[1:]
	}
	if slices.Contains(bn, "..") {
		panic(NewArgumentError(Ref(String("base_directory has ..: " + strconv.Quote(base)))))
	}
	if len(bn)+len(dn) == 0 {
		return "."
	}
	for i := range bn {
		bn[i] = ".."
	}
	return strings.Join(append(bn, dn...), "/")
}

// rbPathUp is the path Pathname#ascend yields after path, "" after the last.
func rbPathUp(path string) string {
	pre, _, ok := rbPathChop(path)
	if !ok || pre == "" {
		return ""
	}
	if p, base, ok := rbPathChop(pre); ok {
		return p + base
	}
	return "/"
}

// rbPathCmp orders paths with "/" before any other character, so a directory's entries stay together.
func rbPathCmp(a, b string) int {
	return strings.Compare(strings.ReplaceAll(a, "/", "\x00"), strings.ReplaceAll(b, "/", "\x00"))
}
