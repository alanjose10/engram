package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"engram/internal/memtree"
	"engram/internal/objectstore"
)

// handleMemories serves both ls and cat from one route (PRD §5). The ".md"
// suffix is the discriminator: every memory file ends in .md by schema, so
// a path without it is a directory. That keeps resolution deterministic
// and avoids a speculative object fetch on every directory request.
func (s *Server) handleMemories(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("user_id")
	if strings.TrimSpace(userID) == "" {
		writeError(w, http.StatusUnprocessableEntity, "missing_user_id", "user_id must not be empty", "user_id")
		return
	}

	path := strings.Trim(r.PathValue("path"), "/")

	if strings.HasSuffix(path, ".md") {
		s.catFile(w, r, userID, path)
		return
	}
	s.listDirectory(w, r, userID, path)
}

// physicalPath translates a logical memory-tree path to its object-store
// key, except the code-owned schema doc, which lives outside every
// user's prefix at the true bucket root (global, not per-user data).
func physicalPath(userID, path string) string {
	if path == objectstore.SchemaObjectName {
		return objectstore.SchemaObjectName
	}
	return objectstore.UserPath(userID, path)
}

func (s *Server) catFile(w http.ResponseWriter, r *http.Request, userID, path string) {
	raw, err := s.tree.Get(r.Context(), physicalPath(userID, path))
	if errors.Is(err, objectstore.ErrNotFound) {
		writeError(w, http.StatusNotFound, "memory_not_found", "no memory file at that path", "")
		return
	}
	if err != nil {
		s.logger.Error("read memory file", "path", path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to read memory file", "")
		return
	}

	file := parseForRead(path, raw)
	body := file.Body
	// Provenance markers are stripped by default; ?provenance=true keeps
	// them, at the cost of no longer matching grep's line numbering.
	if r.URL.Query().Get("provenance") != "true" {
		body = memtree.StripBody(body)
	}

	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, memoryFileResponse{
			Path:              file.Path,
			UpdatedAt:         file.UpdatedAt,
			SourceTranscripts: file.SourceTranscripts,
			Content:           body,
		})
		return
	}

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(body))
}

func (s *Server) listDirectory(w http.ResponseWriter, r *http.Request, userID, path string) {
	prefix := objectstore.UserPath(userID, path)
	if path != "" {
		prefix += "/"
	}
	recursive := r.URL.Query().Get("recursive") == "true"

	entries, err := s.tree.ListDir(r.Context(), prefix, recursive)
	if err != nil {
		s.logger.Error("list memories", "path", path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to list memories", "")
		return
	}

	// The code-owned schema doc lives outside every user's prefix, so a
	// user-scoped listing can never see it structurally — merge it back
	// in at the root only, where `ls /` must keep showing it (PRD §7).
	if path == "" {
		rootEntries, err := s.tree.ListDir(r.Context(), "", false)
		if err != nil {
			s.logger.Error("list root memories", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to list memories", "")
			return
		}
		for _, e := range rootEntries {
			if !e.IsDir && e.Name == objectstore.SchemaObjectName {
				entries = append(entries, e)
			}
		}
	}

	// An object store has no empty directories, so "no entries" and "does
	// not exist" are the same condition — except at the root, which
	// legitimately reads as an empty tree before anything is ingested.
	if len(entries) == 0 && path != "" {
		writeError(w, http.StatusNotFound, "memory_not_found", "no memory directory at that path", "")
		return
	}

	writeJSON(w, http.StatusOK, toDirectoryResponse(path, entries))
}

// parseForRead parses a tree object for the read API, tolerating a missing
// or malformed front-matter block by treating the whole object as the body.
//
// Files the pipeline writes always carry front-matter, but the code-owned
// _schema.md deliberately does not — and cat and grep must still serve it,
// since the tree being self-describing is the point of publishing it inside
// the tree at all (PRD §7). Requiring the format here made cat 500 on it
// and grep skip it silently.
func parseForRead(path string, raw []byte) memtree.File {
	if file, err := memtree.ParseFile(raw); err == nil {
		return file
	}
	return memtree.File{Path: path, Body: string(raw)}
}

func wantsJSON(r *http.Request) bool {
	return r.URL.Query().Get("format") == "json" ||
		strings.Contains(r.Header.Get("Accept"), "application/json")
}
