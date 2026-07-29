package transcripts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// HashPayload canonicalizes body before hashing: decoding generically
// (with UseNumber, so numeric literals round-trip through their original
// text instead of a lossy float64 -- without this, two distinct integers
// above 2^53 can decode to the identical float64 and collide) and
// re-marshaling, which relies on encoding/json sorting object keys
// alphabetically on marshal to make the hash independent of the incoming
// request's key order or whitespace. Without key-order independence, two
// byte-different but semantically identical retries of the same
// Idempotency-Key would hash differently and spuriously 409 instead of
// replaying.
//
// This deliberately hashes the raw request body, not the parsed/validated
// CreateInput: CreateInput.OccurredAt is defaulted to the server's
// wall-clock time when the client omits it, so hashing that
// server-assigned value would make two truly-identical retries (both
// omitting occurred_at) hash differently depending on when each happened
// to arrive, breaking idempotency for the common case of an omitted
// occurred_at. Hashing raw bytes means only what the client actually sent
// affects the hash. (An earlier version of this function hashed
// CreateInput for exactly the reason of avoiding a second full-body
// decode -- caught this regression via a live end-to-end idempotency
// check before it shipped; the double-decode is the cheaper problem to
// have.)
//
// body must already be valid JSON — callers only reach this after
// ParseCreateInput has successfully parsed the same body, so a decode
// error here indicates a bug in that ordering, not a client error.
func HashPayload(body []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return "", fmt.Errorf("canonicalize payload: %w", err)
	}

	canonical, err := json.Marshal(generic)
	if err != nil {
		return "", fmt.Errorf("canonicalize payload: %w", err)
	}

	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}
