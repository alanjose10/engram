package httpapi

import (
	"errors"
	"io"
	"net/http"
	"time"

	"engram/internal/transcripts"
)

func (s *Server) handleCreateTranscript(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, transcripts.MaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusUnprocessableEntity, "body_too_large", "request body exceeds 256KB", "")
			return
		}
		writeError(w, http.StatusBadRequest, "read_error", err.Error(), "")
		return
	}

	input, verr := transcripts.ParseCreateInput(body, time.Now().UTC())
	if verr != nil {
		writeError(w, http.StatusUnprocessableEntity, verr.Code, verr.Message, verr.Field)
		return
	}

	hash, err := transcripts.HashPayload(body)
	if err != nil {
		// Unreachable in practice: ParseCreateInput already proved body is
		// valid JSON above.
		s.logger.Error("hash payload", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to process request", "")
		return
	}
	input.PayloadHash = hash
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		input.IdempotencyKey = &key
	}

	result, err := s.transcripts.Create(r.Context(), input)
	switch {
	case errors.Is(err, transcripts.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "idempotency_key_conflict", "idempotency key reused with a different payload", "")
		return
	case err != nil:
		s.logger.Error("create transcript", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create transcript", "")
		return
	}

	status := http.StatusCreated
	if result.Existed {
		status = http.StatusOK
	}
	writeJSON(w, status, toCreateResponse(result.Transcript, result.JobStatus))
}

func (s *Server) handleGetTranscript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	detail, err := s.transcripts.Get(r.Context(), id)
	if errors.Is(err, transcripts.ErrNotFound) {
		writeError(w, http.StatusNotFound, "transcript_not_found", "transcript not found", "")
		return
	}
	if err != nil {
		s.logger.Error("get transcript", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load transcript", "")
		return
	}

	resp := toGetResponse(detail)
	if r.URL.Query().Get("include_messages") == "true" {
		msgs, err := s.transcripts.AllMessages(r.Context(), id)
		if err != nil {
			s.logger.Error("list all messages", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to load messages", "")
			return
		}
		resp.Messages = toMessageDTOs(msgs)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	after, limit, verr := parseCursorPagination(r.URL.Query())
	if verr != nil {
		writeError(w, http.StatusUnprocessableEntity, verr.Code, verr.Message, verr.Field)
		return
	}

	msgs, total, hasMore, err := s.transcripts.ListMessages(r.Context(), id, after, limit)
	if errors.Is(err, transcripts.ErrNotFound) {
		writeError(w, http.StatusNotFound, "transcript_not_found", "transcript not found", "")
		return
	}
	if err != nil {
		s.logger.Error("list messages", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load messages", "")
		return
	}

	var nextCursor *int
	if hasMore && len(msgs) > 0 {
		last := msgs[len(msgs)-1].Seq
		nextCursor = &last
	}

	writeJSON(w, http.StatusOK, messagesListResponse{
		TranscriptID: id,
		Limit:        limit,
		Total:        total,
		NextCursor:   nextCursor,
		HasMore:      hasMore,
		Messages:     toMessageDTOs(msgs),
	})
}

func (s *Server) handleRetryTranscript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	err := s.transcripts.Retry(r.Context(), id)
	switch {
	case errors.Is(err, transcripts.ErrNotFound):
		writeError(w, http.StatusNotFound, "transcript_not_found", "transcript not found", "")
	case errors.Is(err, transcripts.ErrJobNotFailed):
		writeError(w, http.StatusConflict, "job_not_failed", "job is not in a failed state", "")
	case err != nil:
		s.logger.Error("retry transcript", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to retry job", "")
	default:
		writeJSON(w, http.StatusOK, retryResponse{ID: id, Status: "pending"})
	}
}
