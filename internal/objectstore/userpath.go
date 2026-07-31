package objectstore

// UserPath translates a logical memory-tree path (as validated by
// memtree.ValidatePath, e.g. "profile.md" or "projects/berlin-move.md")
// into its physical object-store key, scoped under one user's namespace
// (PRD §12: "users/{id}/... prefix in the object store"). memtree stays
// untouched by multi-tenancy on purpose — it validates the logical path
// space exactly as before; only this translation, at the object-store
// boundary, knows about users/.
//
// An empty logical path yields the user's own prefix (trailing slash),
// which is what List/ListDir expect as a scoping prefix.
func UserPath(userID, path string) string {
	return "users/" + userID + "/" + path
}
