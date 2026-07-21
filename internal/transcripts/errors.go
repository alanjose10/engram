package transcripts

import "errors"

var (
	ErrNotFound            = errors.New("transcript not found")
	ErrIdempotencyConflict = errors.New("idempotency key reused with a different payload")
	ErrJobNotFailed        = errors.New("job is not in a failed state")
)

// ValidationError carries the PRD §4 error envelope's fields
// ({"error": {"code","message","field"}}) through domain code that has no
// knowledge of HTTP.
type ValidationError struct {
	Code    string
	Message string
	Field   string
}

func (e *ValidationError) Error() string { return e.Message }
