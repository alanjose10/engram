//go:build e2e

// Package e2e drives the running stack as a black box over HTTP — no
// internal packages, no direct DB or object-store access (PRD §10). It
// asserts the contract a real client sees, which is the one thing the
// integration suite deliberately doesn't cover.
//
// Run against a live stack:
//
//	docker compose up -d --build
//	go test -tags e2e ./internal/e2e/
//
// Override the base URL with ENGRAM_BASE_URL (default http://localhost:8080).
package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// testUserID is the user_id every test in this suite ingests under and
// reads back through, unless it specifically needs more than one (e.g.
// the isolation and self_role tests, which name their own).
const testUserID = "e2e-user"

type E2ESuite struct {
	suite.Suite
	baseURL string
	client  *http.Client
}

func TestE2ESuite(t *testing.T) {
	suite.Run(t, new(E2ESuite))
}

func (s *E2ESuite) SetupSuite() {
	s.baseURL = os.Getenv("ENGRAM_BASE_URL")
	if s.baseURL == "" {
		s.baseURL = "http://localhost:8080"
	}
	s.client = &http.Client{Timeout: 15 * time.Second}

	// Fail fast with a clear message if the stack isn't up, rather than
	// letting every test fail on a connection refused.
	resp, err := s.client.Get(s.baseURL + "/healthz")
	require.NoErrorf(s.T(), err, "stack not reachable at %s — run `docker compose up -d` first", s.baseURL)
	defer resp.Body.Close()
	require.Equal(s.T(), http.StatusOK, resp.StatusCode, "stack is not healthy")
}

func (s *E2ESuite) post(path, body string, headers map[string]string) (int, []byte) {
	req, err := http.NewRequest(http.MethodPost, s.baseURL+path, strings.NewReader(body))
	s.Require().NoError(err)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	s.Require().NoError(err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	s.Require().NoError(err)
	return resp.StatusCode, raw
}

func (s *E2ESuite) get(path string) (int, []byte) {
	resp, err := s.client.Get(s.baseURL + path)
	s.Require().NoError(err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	s.Require().NoError(err)
	return resp.StatusCode, raw
}

// getMemories is a small helper so the ~8+ read-path call sites in this
// suite don't need to spell out testUserID's path segment by hand.
// segment is everything after "/memories/{user_id}/", e.g. "" for the
// root, "grep?q=x", or "knowledge/foo.md?format=json".
func (s *E2ESuite) getMemories(segment string) (int, []byte) {
	return s.get("/memories/" + testUserID + "/" + segment)
}

// ingest posts a transcript and returns its id.
func (s *E2ESuite) ingest(body string) string {
	status, raw := s.post("/transcripts", body, nil)
	s.Require().Equal(http.StatusCreated, status, "unexpected response: %s", raw)

	var created struct{ ID string }
	s.Require().NoError(json.Unmarshal(raw, &created))
	s.Require().NotEmpty(created.ID)
	return created.ID
}

// awaitTerminal polls until the job reaches a terminal status, which is how
// a real client discovers the pipeline finished.
func (s *E2ESuite) awaitTerminal(id string) map[string]any {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		status, raw := s.get("/transcripts/" + id)
		s.Require().Equal(http.StatusOK, status)

		var detail map[string]any
		s.Require().NoError(json.Unmarshal(raw, &detail))

		switch detail["status"] {
		case "completed", "completed_with_warnings", "failed":
			return detail
		}
		time.Sleep(300 * time.Millisecond)
	}
	s.FailNowf("timeout", "transcript %s never reached a terminal status", id)
	return nil
}

func transcriptBody(occurredAt string, messages ...string) string {
	return transcriptBodyForUser(testUserID, occurredAt, messages...)
}

// transcriptBodyForUser builds a structured-messages transcript body for a
// specific user_id, alternating role user/assistant by message index — the
// two-party shape most tests need. Tests needing named, multi-party roles
// (self_role attribution) build their own payload instead.
func transcriptBodyForUser(userID, occurredAt string, messages ...string) string {
	var msgs []map[string]any
	for i, m := range messages {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, map[string]any{"seq": i + 1, "role": role, "content": m})
	}
	payload, _ := json.Marshal(map[string]any{"user_id": userID, "occurred_at": occurredAt, "messages": msgs})
	return string(payload)
}

// The headline flow: ingest, wait, then read the resulting memory back
// through the API — never touching Postgres or MinIO directly.
func (s *E2ESuite) TestIngestThenReadBackThroughAPI() {
	id := s.ingest(transcriptBody("2026-07-14T10:00:00Z",
		"I am moving to Berlin in September 2026 for a job at Acme",
		"Congrats! Kreuzberg is nice.",
		"My dog Willow is coming with me, so the flat must allow dogs",
	))

	detail := s.awaitTerminal(id)
	s.Contains([]any{"completed", "completed_with_warnings"}, detail["status"])

	files, ok := detail["memory_files_written"].([]any)
	s.Require().True(ok, "memory_files_written should be populated: %v", detail)
	s.Require().NotEmpty(files)

	path := files[0].(string)

	// cat: default view is stripped markdown.
	status, raw := s.getMemories(path)
	s.Require().Equal(http.StatusOK, status)
	s.Contains(string(raw), "Berlin")
	s.NotContains(string(raw), "^tr_", "provenance markers are stripped by default")

	// cat with provenance keeps the markers.
	status, raw = s.getMemories(path + "?provenance=true")
	s.Require().Equal(http.StatusOK, status)
	s.Contains(string(raw), "^"+id)

	// cat as JSON exposes the code-owned ledger.
	status, raw = s.getMemories(path + "?format=json")
	s.Require().Equal(http.StatusOK, status)
	var file struct {
		Path              string   `json:"path"`
		SourceTranscripts []string `json:"source_transcripts"`
		Content           string   `json:"content"`
	}
	s.Require().NoError(json.Unmarshal(raw, &file))
	s.Equal(path, file.Path)
	s.Contains(file.SourceTranscripts, id)

	// The assistant's own suggestion must not have become a memory.
	s.NotContains(file.Content, "Kreuzberg is nice")
}

func (s *E2ESuite) TestLsWalksTheTree() {
	status, raw := s.getMemories("")
	s.Require().Equal(http.StatusOK, status)

	var root struct {
		Type    string `json:"type"`
		Entries []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"entries"`
	}
	s.Require().NoError(json.Unmarshal(raw, &root))
	s.Equal("directory", root.Type)
	s.Require().NotEmpty(root.Entries)

	// The self-describing schema doc is readable from the tree (PRD §7),
	// even though it lives outside every user's prefix.
	var names []string
	for _, e := range root.Entries {
		names = append(names, e.Name)
	}
	s.Contains(names, "_schema.md")

	status, raw = s.getMemories("_schema.md")
	s.Require().Equal(http.StatusOK, status)
	s.Contains(string(raw), "Memory Tree Schema")
}

// grep's line_number must address the same line the default cat view
// renders — the §5 guarantee that makes grep → cat → jump-to-line work.
func (s *E2ESuite) TestGrepLineNumbersMatchCatView() {
	id := s.ingest(transcriptBody("2026-07-20T10:00:00Z",
		"Grep alignment marker phrase one",
		"ack",
		"Grep alignment marker phrase two",
	))
	s.awaitTerminal(id)

	status, raw := s.getMemories("grep?q=alignment%20marker")
	s.Require().Equal(http.StatusOK, status)

	var result struct {
		Matches []struct {
			File       string `json:"file"`
			LineNumber int    `json:"line_number"`
			Line       string `json:"line"`
		} `json:"matches"`
		FilesScanned int  `json:"files_scanned"`
		Truncated    bool `json:"truncated"`
	}
	s.Require().NoError(json.Unmarshal(raw, &result))
	s.Require().NotEmpty(result.Matches)
	s.Positive(result.FilesScanned)

	match := result.Matches[0]
	status, catRaw := s.getMemories(match.File)
	s.Require().Equal(http.StatusOK, status)

	lines := strings.Split(string(catRaw), "\n")
	s.Require().GreaterOrEqual(len(lines), match.LineNumber, "line_number is past the end of the cat view")
	s.Equal(match.Line, lines[match.LineNumber-1],
		"grep line_number %d must address the same line cat renders", match.LineNumber)
}

func (s *E2ESuite) TestGrepModesAndErrors() {
	// Empty result is 200 with an empty list, not a 404. Asserted on the
	// parsed value rather than the raw bytes — the wire form is compact
	// JSON, so substring matching on a pretty-printed shape is brittle.
	status, raw := s.getMemories("grep?q=zzz-no-such-content-zzz")
	s.Require().Equal(http.StatusOK, status)
	var empty struct {
		Matches []any `json:"matches"`
	}
	s.Require().NoError(json.Unmarshal(raw, &empty))
	s.Empty(empty.Matches)

	// Invalid regex is rejected up front.
	status, raw = s.getMemories("grep?q=%5Bunclosed&regex=true")
	s.Equal(http.StatusUnprocessableEntity, status)
	s.Contains(string(raw), "invalid_regex")

	// A missing query is a validation error, not an empty scan.
	status, raw = s.getMemories("grep")
	s.Equal(http.StatusUnprocessableEntity, status)
	s.Contains(string(raw), "missing_query")
}

// A missing user_id segment is a distinct failure mode from a missing
// query, and doesn't reach the handler's own missing_user_id check at
// all: net/http's ServeMux cleans "/memories//grep" to "/memories/grep/"
// before matching routes, and the {user_id}/{path...} wildcard then
// matches with user_id="grep" — a 301 redirect, not a 422. Pinned here so
// this router-level quirk stays documented rather than silently assumed.
func (s *E2ESuite) TestEmptyUserIDSegmentRedirectsAtTheRouter() {
	noRedirect := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := noRedirect.Get(s.baseURL + "/memories//grep")
	s.Require().NoError(err)
	defer resp.Body.Close()
	s.Equal(http.StatusMovedPermanently, resp.StatusCode)
	s.Equal("/memories/grep/", resp.Header.Get("Location"))
}

// The raw-text ingestion shorthand is a separate code path from the
// structured messages array.
func (s *E2ESuite) TestRawTextTranscriptPath() {
	status, raw := s.post("/transcripts", `{"user_id":"`+testUserID+`","text":"Pasted meeting notes: the team chose Postgres over DynamoDB."}`, nil)
	s.Require().Equal(http.StatusCreated, status, "unexpected response: %s", raw)

	var created struct{ ID string }
	s.Require().NoError(json.Unmarshal(raw, &created))
	detail := s.awaitTerminal(created.ID)
	s.Contains([]any{"completed", "completed_with_warnings"}, detail["status"])

	// The synthetic message is retrievable with the documented role.
	status, raw = s.get("/transcripts/" + created.ID + "/messages")
	s.Require().Equal(http.StatusOK, status)
	var page struct {
		Messages []struct {
			Seq  int    `json:"seq"`
			Role string `json:"role"`
		} `json:"messages"`
	}
	s.Require().NoError(json.Unmarshal(raw, &page))
	s.Require().Len(page.Messages, 1, "the text shorthand normalizes to exactly one message")
	s.Equal("text", page.Messages[0].Role)
	s.Equal(1, page.Messages[0].Seq)
}

func (s *E2ESuite) TestIdempotencyKeySemantics() {
	key := fmt.Sprintf("e2e-idem-%d", time.Now().UnixNano())
	body := transcriptBody("2026-07-14T10:00:00Z", "Idempotency probe")
	headers := map[string]string{"Idempotency-Key": key}

	status, first := s.post("/transcripts", body, headers)
	s.Require().Equal(http.StatusCreated, status)

	// Same key + same payload replays the original resource.
	status, second := s.post("/transcripts", body, headers)
	s.Require().Equal(http.StatusOK, status)

	var a, b struct{ ID string }
	s.Require().NoError(json.Unmarshal(first, &a))
	s.Require().NoError(json.Unmarshal(second, &b))
	s.Equal(a.ID, b.ID)

	// Byte-different but semantically identical JSON must still replay,
	// since the hash is computed over a canonicalized form.
	reordered := `{"messages":[{"content":"Idempotency probe","role":"user","seq":1}],"occurred_at":"2026-07-14T10:00:00Z","user_id":"` + testUserID + `"}`
	status, third := s.post("/transcripts", reordered, headers)
	s.Require().Equal(http.StatusOK, status, "reordered JSON keys must not conflict: %s", third)

	// A genuinely different payload under the same key conflicts.
	status, _ = s.post("/transcripts", transcriptBody("2026-07-14T10:00:00Z", "Different content"), headers)
	s.Equal(http.StatusConflict, status)
}

// A failed job must be recoverable through the public retry endpoint.
func (s *E2ESuite) TestRetryEndpointOnNonFailedJobConflicts() {
	id := s.ingest(transcriptBody("2026-07-14T10:00:00Z", "Retry probe"))
	s.awaitTerminal(id)

	status, raw := s.post("/transcripts/"+id+"/retry", "", nil)
	s.Equal(http.StatusConflict, status, "a completed job is not retryable: %s", raw)
	s.Contains(string(raw), "job_not_failed")
}

func (s *E2ESuite) TestValidationAndNotFoundEnvelopes() {
	cases := []struct {
		name, body, wantCode string
	}{
		{"missing user_id", `{"messages":[{"seq":1,"role":"user","content":"hi"}]}`, "missing_user_id"},
		{"empty messages", `{"user_id":"` + testUserID + `","messages":[]}`, "empty_transcript"},
		{"duplicate seq", `{"user_id":"` + testUserID + `","messages":[{"seq":1,"role":"user","content":"a"},{"seq":1,"role":"user","content":"b"}]}`, "duplicate_seq"},
		{"metadata null", `{"user_id":"` + testUserID + `","messages":[{"seq":1,"role":"user","content":"hi"}],"metadata":null}`, "invalid_metadata"},
		{"oversized text", `{"user_id":"` + testUserID + `","text":"` + strings.Repeat("x", 120_000) + `"}`, "content_too_large"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			status, raw := s.post("/transcripts", tc.body, nil)
			s.Equal(http.StatusUnprocessableEntity, status)
			s.Contains(string(raw), tc.wantCode)
		})
	}

	status, raw := s.get("/transcripts/tr_definitely_missing")
	s.Equal(http.StatusNotFound, status)
	s.Contains(string(raw), "transcript_not_found")

	status, raw = s.getMemories("knowledge/definitely-missing.md")
	s.Equal(http.StatusNotFound, status)
	s.Contains(string(raw), "memory_not_found")
}

// Ingesting the same content twice without a key deliberately produces two
// transcripts (PRD §4's documented tradeoff). What must hold is that the
// merge path degrades gracefully rather than corrupting the file.
func (s *E2ESuite) TestDuplicateContentWithoutKeyStillYieldsReadableTree() {
	body := transcriptBody("2026-07-21T10:00:00Z", "Duplicate-content probe about sailing")

	first := s.ingest(body)
	second := s.ingest(body)
	s.NotEqual(first, second, "without a key, identical content becomes two transcripts")

	s.awaitTerminal(first)
	detail := s.awaitTerminal(second)

	files, _ := detail["memory_files_written"].([]any)
	if len(files) == 0 {
		return // second transcript's facts were absorbed with nothing new to write
	}

	status, raw := s.getMemories(files[0].(string) + "?format=json")
	s.Require().Equal(http.StatusOK, status)

	var file struct {
		SourceTranscripts []string `json:"source_transcripts"`
	}
	s.Require().NoError(json.Unmarshal(raw, &file))
	s.NotEmpty(file.SourceTranscripts)
}

// The sharpest black-box proof that read-side isolation actually holds
// through the real HTTP contract: two different user_ids never see each
// other's memory files, even at the identical logical path.
func (s *E2ESuite) TestDifferentUsersHaveIsolatedTrees() {
	const alice = "e2e-alice-isolation"
	const bob = "e2e-bob-isolation"

	body := transcriptBodyForUser(alice, "2026-07-22T10:00:00Z",
		"I am moving to Lisbon in October 2026 for a sabbatical")
	id := s.ingest(body)
	detail := s.awaitTerminal(id)
	s.Contains([]any{"completed", "completed_with_warnings"}, detail["status"])

	files, ok := detail["memory_files_written"].([]any)
	s.Require().True(ok, "memory_files_written should be populated: %v", detail)
	s.Require().NotEmpty(files)
	path := files[0].(string)

	status, raw := s.get("/memories/" + alice + "/" + path)
	s.Require().Equal(http.StatusOK, status)
	s.Contains(string(raw), "Lisbon")

	status, raw = s.get("/memories/" + bob + "/" + path)
	s.Equal(http.StatusNotFound, status, "the same logical path must not be visible under a different user_id: %s", raw)
}

// self_role no longer relabels anyone's role/name in the transcript
// (M10 stopped flattening third parties to "assistant"; M11 stopped
// flattening self to "user" too — DECISIONS.md). The stub provider reads
// Transcript.SelfName (falling back to "user") to know which speaker is
// self, and only extracts that speaker's turns, so it directly proves
// attribution without needing a scripted or real provider.
func (s *E2ESuite) TestSelfRoleAttributesFactsToTheRightSpeaker() {
	meeting := func(userID, selfRole string) string {
		payload, _ := json.Marshal(map[string]any{
			"user_id":     userID,
			"self_role":   selfRole,
			"occurred_at": "2026-07-23T10:00:00Z",
			"messages": []map[string]any{
				{"seq": 1, "role": "Alice", "content": "Alice is planning a solo trip to Kyoto in November 2026"},
				{"seq": 2, "role": "Bob", "content": "Bob is planning a work trip to Nairobi in December 2026"},
			},
		})
		return string(payload)
	}

	const aliceUser = "e2e-alice-selfrole"
	const bobUser = "e2e-bob-selfrole"

	aliceID := s.ingest(meeting(aliceUser, "Alice"))
	bobID := s.ingest(meeting(bobUser, "Bob"))

	aliceDetail := s.awaitTerminal(aliceID)
	bobDetail := s.awaitTerminal(bobID)

	aliceFiles, _ := aliceDetail["memory_files_written"].([]any)
	s.Require().NotEmpty(aliceFiles, "alice's own statement must have been extracted: %v", aliceDetail)
	bobFiles, _ := bobDetail["memory_files_written"].([]any)
	s.Require().NotEmpty(bobFiles, "bob's own statement must have been extracted: %v", bobDetail)

	status, raw := s.get("/memories/" + aliceUser + "/" + aliceFiles[0].(string) + "?format=json")
	s.Require().Equal(http.StatusOK, status)
	var aliceFile struct {
		Content string `json:"content"`
	}
	s.Require().NoError(json.Unmarshal(raw, &aliceFile))
	s.Contains(aliceFile.Content, "Kyoto", "alice's own statement must be attributed to her")
	s.NotContains(aliceFile.Content, "Nairobi", "bob's statement must be excluded from alice's tree")

	status, raw = s.get("/memories/" + bobUser + "/" + bobFiles[0].(string) + "?format=json")
	s.Require().Equal(http.StatusOK, status)
	var bobFile struct {
		Content string `json:"content"`
	}
	s.Require().NoError(json.Unmarshal(raw, &bobFile))
	s.Contains(bobFile.Content, "Nairobi", "bob's own statement must be attributed to him")
	s.NotContains(bobFile.Content, "Kyoto", "alice's statement must be excluded from bob's tree")
}
