package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

func HashLines(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}
