package main

import "crypto/sha256"

// idDeduper tracks seen event_id values using truncated 128-bit SHA-256 digests
// (map[[16]byte]struct{}) so Go's GC performs zero pointer scanning while
// keeping memory around ~30 MiB per 1M unique events.
type idDeduper struct {
	seen map[[16]byte]struct{}
}

func newIDDeduper() *idDeduper {
	return &idDeduper{
		seen: make(map[[16]byte]struct{}),
	}
}

// Seen returns true if eventID was already observed, otherwise records it and
// returns false.
func (d *idDeduper) Seen(eventID string) bool {
	sum := sha256.Sum256([]byte(eventID))
	var key [16]byte
	copy(key[:], sum[:16])
	if _, exists := d.seen[key]; exists {
		return true
	}
	d.seen[key] = struct{}{}
	return false
}
