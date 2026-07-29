package transcripts

import "testing"

func TestHashPayload_KeyOrderIndependent(t *testing.T) {
	hashA, err := HashPayload([]byte(`{"a":1,"b":2}`))
	if err != nil {
		t.Fatalf("hash a: %v", err)
	}
	hashB, err := HashPayload([]byte(`{"b": 2, "a": 1}`))
	if err != nil {
		t.Fatalf("hash b: %v", err)
	}

	if hashA != hashB {
		t.Fatalf("expected key-order-independent hashes to match: %s != %s", hashA, hashB)
	}
}

func TestHashPayload_LargeIntegerPrecisionPreserved(t *testing.T) {
	// Two distinct integers either side of 2^53 must NOT collide via a
	// float64 round-trip -- that would make Store.Create treat a
	// genuinely different request as an idempotent replay.
	hashA, err := HashPayload([]byte(`{"big_id": 9007199254740992}`))
	if err != nil {
		t.Fatalf("hash a: %v", err)
	}
	hashB, err := HashPayload([]byte(`{"big_id": 9007199254740993}`))
	if err != nil {
		t.Fatalf("hash b: %v", err)
	}

	if hashA == hashB {
		t.Fatalf("expected distinct large integers to hash differently, got matching hash %s", hashA)
	}
}

func TestHashPayload_DifferentContentDiffers(t *testing.T) {
	hashA, err := HashPayload([]byte(`{"a":1}`))
	if err != nil {
		t.Fatalf("hash a: %v", err)
	}
	hashB, err := HashPayload([]byte(`{"a":2}`))
	if err != nil {
		t.Fatalf("hash b: %v", err)
	}

	if hashA == hashB {
		t.Fatalf("expected different content to hash differently")
	}
}

func TestHashPayload_Format(t *testing.T) {
	hash, err := HashPayload([]byte(`{"a":1}`))
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if len(hash) != 64 {
		t.Fatalf("expected 64 hex chars, got %d: %s", len(hash), hash)
	}
	for _, c := range hash {
		isLowerHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isLowerHex {
			t.Fatalf("expected lowercase hex, got char %q in %s", c, hash)
		}
	}
}

func TestHashPayload_InvalidJSON(t *testing.T) {
	if _, err := HashPayload([]byte(`not json`)); err == nil {
		t.Fatal("expected an error for invalid JSON input")
	}
}
