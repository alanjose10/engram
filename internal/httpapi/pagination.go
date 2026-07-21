package httpapi

import (
	"net/url"
	"strconv"

	"engram/internal/transcripts"
)

const (
	defaultMessagesLimit = 100
	maxMessagesLimit     = 500
)

// parseCursorPagination reads the `after`/`limit` query params used by
// GET /transcripts/:id/messages (keyset pagination on seq, not offset —
// see TASKS.md M1 notes for why).
func parseCursorPagination(q url.Values) (after *int, limit int, verr *transcripts.ValidationError) {
	limit = defaultMessagesLimit
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, 0, &transcripts.ValidationError{Code: "invalid_limit", Field: "limit", Message: "limit must be an integer"}
		}
		if n < 1 {
			return nil, 0, &transcripts.ValidationError{Code: "invalid_limit", Field: "limit", Message: "limit must be at least 1"}
		}
		limit = min(n, maxMessagesLimit)
	}

	if raw := q.Get("after"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, 0, &transcripts.ValidationError{Code: "invalid_after", Field: "after", Message: "after must be an integer"}
		}
		after = &n
	}

	return after, limit, nil
}
