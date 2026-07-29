package httpapi

import (
	"time"

	"engram/internal/objectstore"
)

type memoryFileResponse struct {
	Path              string    `json:"path"`
	UpdatedAt         time.Time `json:"updated_at"`
	SourceTranscripts []string  `json:"source_transcripts"`
	Content           string    `json:"content"`
}

type directoryEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Size and UpdatedAt are meaningless for a common prefix, so they are
	// omitted on directory entries rather than reported as zero.
	Size      int64      `json:"size,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type directoryResponse struct {
	Path    string           `json:"path"`
	Type    string           `json:"type"`
	Entries []directoryEntry `json:"entries"`
}

func toDirectoryResponse(path string, entries []objectstore.Entry) directoryResponse {
	resp := directoryResponse{Path: path, Type: "directory", Entries: []directoryEntry{}}
	for _, e := range entries {
		if e.IsDir {
			resp.Entries = append(resp.Entries, directoryEntry{Name: e.Name, Type: "directory"})
			continue
		}
		updatedAt := e.UpdatedAt
		resp.Entries = append(resp.Entries, directoryEntry{
			Name:      e.Name,
			Type:      "file",
			Size:      e.Size,
			UpdatedAt: &updatedAt,
		})
	}
	return resp
}

type grepMatch struct {
	File       string    `json:"file"`
	LineNumber int       `json:"line_number"`
	Line       string    `json:"line"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type grepResponse struct {
	Query        string      `json:"query"`
	Matches      []grepMatch `json:"matches"`
	FilesScanned int         `json:"files_scanned"`
	Truncated    bool        `json:"truncated"`
}
