// Package memtree implements the memory tree's file-format primitives:
// path/slug validation, front-matter parsing, provenance markers, and
// fresh-file rendering (PRD §7). It has no DB or object-store dependency
// so it's fully unit-testable offline; the worker (M5) and read API (M6)
// build on top of it.
package memtree

import (
	"fmt"
	"regexp"
	"strings"
)

// The six fixed top-level categories (PRD §7). The LLM may create files
// and subdirectories below these, but may never invent a new top-level
// category — ValidatePath is the enforcement point for that invariant.
const (
	CategoryProfile     = "profile"
	CategoryPreferences = "preferences"
	CategoryPeople      = "people"
	CategoryProjects    = "projects"
	CategoryKnowledge   = "knowledge"
	CategoryEvents      = "events"
)

// ProfilePath is the single fixed file for the profile category (PRD §9:
// "single fixed file; slug is ignored").
const ProfilePath = "profile.md"

// categoriesWithDirectories excludes profile, which is a fixed file, not
// a directory category.
var categoriesWithDirectories = map[string]bool{
	CategoryPreferences: true,
	CategoryPeople:      true,
	CategoryProjects:    true,
	CategoryKnowledge:   true,
	CategoryEvents:      true,
}

// reservedNames can never be a routing target: grep is reserved at the
// top level for the read API (PRD §5), and _schema.md is the code-owned
// tree-schema doc the router never targets (PRD §7).
var reservedNames = map[string]bool{
	"grep":       true,
	"_schema.md": true,
}

// slugPattern is the PRD's own slug rule (§9), reused verbatim here
// rather than inventing a separate one for path validation.
var slugPattern = regexp.MustCompile(`^[a-z0-9-]{1,60}$`)

// eventFilePattern additionally requires an events/ filename stem to
// start with a yyyy-mm date prefix (PRD §7: "dates in filenames only
// under events/", e.g. events/2026-09-berlin-relocation.md).
var eventFilePattern = regexp.MustCompile(`^\d{4}-\d{2}-[a-z0-9-]{1,60}$`)

// maxSegments is the PRD's "depth cap 3" (§7), interpreted as at most 3
// path segments below memories/ (category/[subdir/]file.md).
const maxSegments = 3

// ValidatePath enforces the tree schema's naming and structure rules
// (PRD §7) against a path relative to the memories/ root, e.g.
// "projects/berlin-move.md" or "profile.md". It is the single
// authoritative gate between LLM-proposed paths and anything actually
// written to the object store.
func ValidatePath(p string) error {
	if reservedNames[p] {
		return fmt.Errorf("memtree: %q is a reserved name", p)
	}
	if !strings.HasSuffix(p, ".md") {
		return fmt.Errorf("memtree: path %q must end in .md", p)
	}
	if p == ProfilePath {
		return nil
	}

	segments := strings.Split(p, "/")
	if len(segments) < 2 {
		return fmt.Errorf("memtree: path %q must be under a category directory", p)
	}
	if len(segments) > maxSegments {
		return fmt.Errorf("memtree: path %q exceeds max depth of %d segments", p, maxSegments)
	}

	category := segments[0]
	if !categoriesWithDirectories[category] {
		return fmt.Errorf("memtree: %q is not a valid top-level category", category)
	}

	rest := segments[1:]
	for i, seg := range rest {
		name := seg
		if i == len(rest)-1 {
			name = strings.TrimSuffix(seg, ".md")
		}
		if !slugPattern.MatchString(name) {
			return fmt.Errorf("memtree: segment %q in path %q is not a valid slug", seg, p)
		}
	}

	if category == CategoryEvents {
		stem := strings.TrimSuffix(rest[len(rest)-1], ".md")
		if !eventFilePattern.MatchString(stem) {
			return fmt.Errorf("memtree: events file %q must start with a yyyy-mm date prefix", p)
		}
	}

	return nil
}

// Category returns the top-level category a path belongs to. It does
// only enough validation to extract the category — call ValidatePath for
// full validation.
func Category(p string) (string, bool) {
	if p == ProfilePath {
		return CategoryProfile, true
	}
	segments := strings.SplitN(p, "/", 2)
	if len(segments) < 2 || !categoriesWithDirectories[segments[0]] {
		return "", false
	}
	return segments[0], true
}
