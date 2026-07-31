// Command seed_examples ingests every examples/NNNN_*.json transcript in
// filename order — numeric prefixes define the sequence, since some
// files build on ones ingested earlier (a later file may merge into a
// memory file an earlier one created).
//
// Idempotent by design: each file's Idempotency-Key is derived from
// sha256(user_id + ":" + raw messages-or-text bytes), computed fresh on
// every run directly from the file on disk. An unchanged file always
// reproduces the same key, so re-running this program replays (200)
// rather than duplicates every already-ingested file — safe to run
// repeatedly, the same way you'd rerun a migration runner. Add a new
// examples/NNNN_*.json and rerun to pick up just that one.
//
// Note: the key only covers user_id + messages, per the project's
// explicit choice — not occurred_at/self_role/metadata. Editing one of
// those on an already-seeded file without touching messages will 409
// (key matches, but the server's payload_hash — computed over the whole
// body — won't) rather than silently updating. That's a safe failure
// mode, not a bug: it stops and tells you something changed.
//
// Usage:
//
//	go run scripts/seed_examples.go [--base-url http://localhost:8080]
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
)

func main() {
	baseURL := flag.String("base-url", "http://localhost:8080", "engram API base URL")
	flag.Parse()

	files, err := filepath.Glob("examples/[0-9]*.json")
	if err != nil {
		fmt.Fprintln(os.Stderr, "glob examples:", err)
		os.Exit(1)
	}
	sort.Strings(files)
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "no examples/NNNN_*.json files found")
		os.Exit(1)
	}

	for _, f := range files {
		if err := seed(*baseURL, f); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", filepath.Base(f), err)
			os.Exit(1)
		}
	}
	fmt.Println("\ndone.")
}

func seed(baseURL, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	key, err := idempotencyKey(raw)
	if err != nil {
		return fmt.Errorf("compute idempotency key: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, baseURL+"/transcripts", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("post: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(body, &created) // best-effort, only used for display

	name := filepath.Base(path)
	switch resp.StatusCode {
	case http.StatusCreated:
		fmt.Printf("==> %s: created  (%s)\n", name, created.ID)
	case http.StatusOK:
		fmt.Printf("==> %s: replayed (%s, already ingested)\n", name, created.ID)
	default:
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, body)
	}
	return nil
}

// idempotencyKey derives a deterministic key from user_id + messages (or
// text, for the {"text":...} shorthand). Reading straight from the raw
// file bytes rather than re-marshaling a parsed structure means an
// unchanged file always reproduces byte-identical input to the hash, no
// canonicalization needed.
func idempotencyKey(raw []byte) (string, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}

	var userID string
	if v, ok := payload["user_id"]; ok {
		if err := json.Unmarshal(v, &userID); err != nil {
			return "", fmt.Errorf("user_id: %w", err)
		}
	}

	content, ok := payload["messages"]
	if !ok {
		content, ok = payload["text"]
	}
	if !ok {
		return "", fmt.Errorf("payload has neither messages nor text")
	}

	h := sha256.New()
	h.Write([]byte(userID))
	h.Write([]byte(":"))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil)), nil
}
