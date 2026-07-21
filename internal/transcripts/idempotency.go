package transcripts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// HashPayload canonicalizes body before hashing: decoding into a generic
// any and re-marshaling relies on encoding/json sorting object keys
// alphabetically on marshal, so the hash is independent of the incoming
// request's key order or whitespace. Without this, two byte-different but
// semantically identical retries of the same Idempotency-Key would hash
// differently and spuriously 409 instead of replaying. As a side effect,
// JSON numbers decode to float64 and re-marshal in normalized form, so
// "1.50" and "1.5" also hash identically — at the cost of float64
// precision on integers beyond 2^53, which doesn't matter for this
// schema's fields (seq is a small int; everything else is strings or
// free-form metadata).
//
// body must already be valid JSON — callers only reach this after
// ParseCreateInput has successfully parsed the same body, so a decode
// error here indicates a bug in that ordering, not a client error.
func HashPayload(body []byte) (string, error) {
	var generic any
	if err := json.Unmarshal(body, &generic); err != nil {
		return "", fmt.Errorf("canonicalize payload: %w", err)
	}

	canonical, err := json.Marshal(generic)
	if err != nil {
		return "", fmt.Errorf("canonicalize payload: %w", err)
	}

	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}
