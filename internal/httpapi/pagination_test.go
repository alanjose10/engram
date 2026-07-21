package httpapi

import (
	"net/url"
	"testing"
)

func TestParseCursorPagination_Defaults(t *testing.T) {
	after, limit, verr := parseCursorPagination(url.Values{})
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if after != nil {
		t.Fatalf("expected nil cursor by default, got %v", *after)
	}
	if limit != defaultMessagesLimit {
		t.Fatalf("expected default limit %d, got %d", defaultMessagesLimit, limit)
	}
}

func TestParseCursorPagination_ValidValues(t *testing.T) {
	q := url.Values{"after": {"42"}, "limit": {"10"}}
	after, limit, verr := parseCursorPagination(q)
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if after == nil || *after != 42 {
		t.Fatalf("expected cursor 42, got %v", after)
	}
	if limit != 10 {
		t.Fatalf("expected limit 10, got %d", limit)
	}
}

func TestParseCursorPagination_NonNumericAfter(t *testing.T) {
	_, _, verr := parseCursorPagination(url.Values{"after": {"abc"}})
	if verr == nil || verr.Code != "invalid_after" {
		t.Fatalf("expected invalid_after, got %+v", verr)
	}
}

func TestParseCursorPagination_NonNumericLimit(t *testing.T) {
	_, _, verr := parseCursorPagination(url.Values{"limit": {"abc"}})
	if verr == nil || verr.Code != "invalid_limit" {
		t.Fatalf("expected invalid_limit, got %+v", verr)
	}
}

func TestParseCursorPagination_LimitZeroRejected(t *testing.T) {
	_, _, verr := parseCursorPagination(url.Values{"limit": {"0"}})
	if verr == nil || verr.Code != "invalid_limit" {
		t.Fatalf("expected invalid_limit, got %+v", verr)
	}
}

func TestParseCursorPagination_LimitClampedToMax(t *testing.T) {
	_, limit, verr := parseCursorPagination(url.Values{"limit": {"10000"}})
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if limit != maxMessagesLimit {
		t.Fatalf("expected limit clamped to %d, got %d", maxMessagesLimit, limit)
	}
}
