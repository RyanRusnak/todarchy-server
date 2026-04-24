package store

import (
	"crypto/sha256"
	"encoding/hex"
)

// ComputeETag returns a strong, quoted ETag per RFC 7232. It is the
// hex-encoded SHA-256 of the blob wrapped in double quotes, e.g.
// "\"abc123...\"". Deterministic so equal blobs always hash equal.
func ComputeETag(blob []byte) string {
	sum := sha256.Sum256(blob)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}
