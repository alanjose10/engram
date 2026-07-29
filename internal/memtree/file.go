package memtree

import (
	"fmt"
	"strings"
	"time"
)

// File is the parsed representation of a memory file: code-owned
// front-matter plus the markdown body. Front-matter is entirely
// code-owned — the service parses and reserializes path, updated_at, and
// source_transcripts; the merge LLM only ever sees and returns the body
// (PRD §7, §8).
type File struct {
	Path              string
	UpdatedAt         time.Time
	SourceTranscripts []string
	Body              string
}

const frontMatterDelim = "---"

// ParseFile parses a complete memory file (front-matter + body) as
// stored in the object store. This is intentionally not a general YAML
// parser: the front-matter schema is fixed to exactly three code-owned
// keys and never contains arbitrary content, so hand-rolling a parser
// for that fixed shape avoids a dependency that would buy generality
// this format never uses.
func ParseFile(raw []byte) (File, error) {
	lines := strings.Split(string(raw), "\n")

	if len(lines) < 1 || strings.TrimSpace(lines[0]) != frontMatterDelim {
		return File{}, fmt.Errorf("memtree: missing opening front-matter delimiter")
	}

	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == frontMatterDelim {
			end = i
			break
		}
	}
	if end == -1 {
		return File{}, fmt.Errorf("memtree: missing closing front-matter delimiter")
	}

	var f File
	for _, line := range lines[1:end] {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "path":
			f.Path = value
		case "updated_at":
			t, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return File{}, fmt.Errorf("memtree: invalid updated_at %q: %w", value, err)
			}
			f.UpdatedAt = t
		case "source_transcripts":
			f.SourceTranscripts = parseTranscriptList(value)
		}
	}

	if f.Path == "" {
		return File{}, fmt.Errorf("memtree: front-matter missing path")
	}
	if f.UpdatedAt.IsZero() {
		return File{}, fmt.Errorf("memtree: front-matter missing updated_at")
	}

	f.Body = strings.TrimPrefix(strings.Join(lines[end+1:], "\n"), "\n")
	return f, nil
}

func parseTranscriptList(value string) []string {
	value = strings.TrimSuffix(strings.TrimPrefix(value, "["), "]")
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// Bytes reserializes f back into a complete memory file, in the same
// format ParseFile accepts.
func (f File) Bytes() []byte {
	var b strings.Builder
	b.WriteString(frontMatterDelim + "\n")
	fmt.Fprintf(&b, "path: %s\n", f.Path)
	fmt.Fprintf(&b, "updated_at: %s\n", f.UpdatedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "source_transcripts: [%s]\n", strings.Join(f.SourceTranscripts, ", "))
	b.WriteString(frontMatterDelim + "\n\n")
	b.WriteString(f.Body)
	return []byte(b.String())
}
