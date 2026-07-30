package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"engram/internal/memtree"
)

// maxGrepMatches caps a grep response; hitting it sets truncated (PRD §5).
const maxGrepMatches = 100

// handleGrep scans the tree for a query (PRD §5).
//
// Implementation is list + download + scan, in process. That is fine at
// this scale (hundreds of files) and keeps the read path dependency-free;
// the documented upgrade path is indexing file contents on write into
// Postgres full-text (§12).
func (s *Server) handleGrep(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := q.Get("q")
	if query == "" {
		writeError(w, http.StatusUnprocessableEntity, "missing_query", "q is required", "q")
		return
	}

	matcher, verr := buildMatcher(query, q.Get("regex") == "true", q.Get("ignore_case") == "true")
	if verr != nil {
		writeError(w, http.StatusUnprocessableEntity, verr.code, verr.message, verr.field)
		return
	}

	scope := strings.Trim(q.Get("path"), "/")
	prefix := ""
	if scope != "" {
		prefix = scope + "/"
	}

	paths, err := s.tree.List(r.Context())
	if err != nil {
		s.logger.Error("grep: list tree", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to list memories", "")
		return
	}

	resp := grepResponse{Query: query, Matches: []grepMatch{}}
	for _, path := range paths {
		if prefix != "" && !strings.HasPrefix(path, prefix) {
			continue
		}

		// Fetch one past the cap so a full page can be distinguished from a
		// genuinely truncated one: exactly maxGrepMatches hits with nothing
		// left would otherwise report truncated:true and send a client
		// chasing a page that doesn't exist.
		matches, err := s.grepFile(r.Context(), path, matcher, maxGrepMatches+1-len(resp.Matches))
		if err != nil {
			// One malformed or unreadable file shouldn't fail the whole
			// search — skip it and keep scanning. It is not counted as
			// scanned, since nothing in it was actually searched.
			s.logger.Warn("grep: skipping file", "path", path, "error", err)
			continue
		}
		resp.FilesScanned++
		resp.Matches = append(resp.Matches, matches...)

		if len(resp.Matches) > maxGrepMatches {
			resp.Matches = resp.Matches[:maxGrepMatches]
			resp.Truncated = true
			break
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) grepFile(ctx context.Context, path string, matcher func(string) bool, limit int) ([]grepMatch, error) {
	raw, err := s.tree.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	file := parseForRead(path, raw)

	// Scan the same stripped view cat serves by default, so a match's
	// line_number addresses the line the caller will actually see.
	var matches []grepMatch
	for i, line := range strings.Split(memtree.StripBody(file.Body), "\n") {
		if len(matches) >= limit {
			break
		}
		if !matcher(line) {
			continue
		}
		matches = append(matches, grepMatch{
			File:       path,
			LineNumber: i + 1,
			Line:       line,
			UpdatedAt:  file.UpdatedAt,
		})
	}
	return matches, nil
}

type matcherError struct{ code, message, field string }

// buildMatcher returns the line predicate. Substring is the default;
// regex is opt-in and compiled up front so an invalid pattern is a 422
// rather than a per-file failure. Go's RE2 engine has no backtracking, so
// a user-supplied pattern cannot cause catastrophic blowup.
func buildMatcher(query string, useRegex, ignoreCase bool) (func(string) bool, *matcherError) {
	if useRegex {
		pattern := query
		if ignoreCase {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, &matcherError{code: "invalid_regex", message: err.Error(), field: "q"}
		}
		return re.MatchString, nil
	}

	if ignoreCase {
		lowered := strings.ToLower(query)
		return func(line string) bool {
			return strings.Contains(strings.ToLower(line), lowered)
		}, nil
	}
	return func(line string) bool {
		return strings.Contains(line, query)
	}, nil
}
