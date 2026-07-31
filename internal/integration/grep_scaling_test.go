//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"engram/internal/httpapi"
	"engram/internal/memtree"
	"engram/internal/objectstore"
	"engram/internal/transcripts"
)

// TestGrepScalingCurve measures how grep degrades with tree size.
//
// grep is "list + download + scan" in process (PRD §5), so its cost is
// O(files) per request with an object-store round trip per file. That is
// documented as fine "at this scale" — this test exists to put a number on
// where "this scale" ends, rather than leaving it an assertion.
//
// Two queries are timed at each size:
//   - a MISS, which forces a full scan of every file — the honest worst case
//   - a HIT that saturates the 100-match cap early, which is the best case
//     because the loop breaks out after a few files
//
// It is a measurement, not a pass/fail assertion: the only thing asserted
// is that a full scan stays under a generous ceiling, so this fails loudly
// if grep ever becomes accidentally quadratic.
func TestGrepScalingCurve(t *testing.T) {
	if testing.Short() {
		t.Skip("scaling curve is slow; skipped in -short")
	}

	ctx := context.Background()
	pool := startPostgres(t)
	tree := startMinio(t)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httpapi.NewServer(logger, pool, transcripts.NewStore(pool), tree)
	ts := httptest.NewServer(srv.Handler)
	t.Cleanup(ts.Close)

	// Cumulative checkpoints: seed up to each size, then measure.
	checkpoints := []int{100, 500, 1000, 2500, 5000}

	type row struct {
		files     int
		missMs    int64
		hitMs     int64
		hitCount  int
		truncated bool
	}
	var results []row

	seeded := 0
	for _, target := range checkpoints {
		seedFiles(t, tree, seeded, target)
		seeded = target

		// Warm up so the first measurement doesn't absorb connection setup.
		queryGrep(t, ts.URL, "q=warmup-no-match")

		missStart := time.Now()
		miss := queryGrep(t, ts.URL, "q=zzz-definitely-absent-zzz")
		missMs := time.Since(missStart).Milliseconds()
		require.Empty(t, miss.Matches)
		require.Equal(t, target, miss.FilesScanned, "a miss must scan every file")

		hitStart := time.Now()
		hit := queryGrep(t, ts.URL, "q=recurring+marker+phrase")
		hitMs := time.Since(hitStart).Milliseconds()

		results = append(results, row{
			files: target, missMs: missMs,
			hitMs: hitMs, hitCount: len(hit.Matches), truncated: hit.Truncated,
		})

		// Guard against an accidental O(n^2): a full scan of 5k small files
		// should be seconds, not minutes.
		require.Less(t, missMs, int64(120_000),
			"full-scan grep over %d files took %dms — suspiciously slow", target, missMs)
	}

	t.Log("")
	t.Log("grep scaling curve (local MinIO, sequential GET per file)")
	t.Log("  files │ full scan (miss) │ capped scan (hit) │ matches │ truncated")
	t.Log("  ──────┼──────────────────┼───────────────────┼─────────┼──────────")
	for _, r := range results {
		t.Logf("  %5d │ %13d ms │ %14d ms │ %7d │ %v",
			r.files, r.missMs, r.hitMs, r.hitCount, r.truncated)
	}
	t.Log("")

	_ = ctx
}

// seedFiles writes synthetic memory files in [from, to), shaped like real
// ones: front-matter, a heading, and several provenance-marked fact lines.
func seedFiles(t *testing.T, tree *objectstore.Tree, from, to int) {
	t.Helper()
	start := time.Now()

	const parallelism = 16
	jobs := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error

	for range parallelism {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				file := memtree.File{
					Path:              fmt.Sprintf("knowledge/seeded-topic-%05d.md", i),
					UpdatedAt:         time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
					SourceTranscripts: []string{"tr_seed"},
					Body:              seededBody(i),
				}
				if err := tree.Put(context.Background(), objectstore.UserPath(testUserID, file.Path), file.Bytes()); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	for i := from; i < to; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	require.NoError(t, firstErr)

	t.Logf("seeded %d files (total %d) in %s", to-from, to, time.Since(start).Round(time.Millisecond))
}

func seededBody(i int) string {
	body := fmt.Sprintf("# Seeded topic %d\n\n", i)
	for line := range 8 {
		body += fmt.Sprintf("- Synthetic fact %d-%d about a subject worth remembering ^tr_seed @2026-07-14\n", i, line)
	}
	// Every 10th file carries the phrase the HIT query looks for, so the
	// 100-match cap is reached after ~13 files rather than requiring a
	// full scan.
	if i%10 == 0 {
		body += "- This line contains the recurring marker phrase ^tr_seed @2026-07-14\n"
	}
	return body
}

type grepResult struct {
	Matches      []map[string]any `json:"matches"`
	FilesScanned int              `json:"files_scanned"`
	Truncated    bool             `json:"truncated"`
}

func queryGrep(t *testing.T, baseURL, query string) grepResult {
	t.Helper()
	resp, err := http.Get(baseURL + "/memories/" + testUserID + "/grep?" + query)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var result grepResult
	require.NoError(t, decodeJSON(resp.Body, &result))
	return result
}
