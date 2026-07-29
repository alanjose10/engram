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
	path := strings.Trim(r.PathValue("path"), "/")

	if strings.HasSuffix(path, ".md") {
		s.catFile(w, r, path)
		return
	}
	s.listDirectory(w, r, path)
}

func (s *Server) catFile(w http.ResponseWriter, r *http.Request, path string) {
	raw, err := s.tree.Get(r.Context(), path)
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

func (s *Server) listDirectory(w http.ResponseWriter, r *http.Request, path string) {
	prefix := ""
	if path != "" {
		prefix = path + "/"
	}
	recursive := r.URL.Query().Get("recursive") == "true"

	entries, err := s.tree.ListDir(r.Context(), prefix, recursive)
	if err != nil {
		s.logger.Error("list memories", "path", path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to list memories", "")
		return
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
