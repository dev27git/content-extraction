package extract

import (
	"bufio"
	"strings"
	"unicode/utf8"
)

const maxScannerTokenBytes = 8 * 1024 * 1024

func SplitLines(text string) []string {
	if text == "" {
		return nil
	}

	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerTokenBytes)

	var lines []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > 0 {
		return lines
	}

	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	return []string{trimmed}
}

func LooksTextual(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	if !utf8.Valid(data) {
		return false
	}

	limit := min(len(data), 8192)
	control := 0
	for _, b := range data[:limit] {
		if b == 0 {
			return false
		}
		if b < 32 && b != '\n' && b != '\r' && b != '\t' {
			control++
		}
	}
	return float64(control)/float64(limit) < 0.02
}
