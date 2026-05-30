package extract

import (
	"path/filepath"
	"strings"
)

var sourceExtensions = map[string]string{
	".c": "C", ".cc": "C++", ".cpp": "C++", ".cs": "C#", ".css": "CSS",
	".go": "Go", ".h": "C/C++ Header", ".hpp": "C++ Header", ".html": "HTML",
	".java": "Java", ".js": "JavaScript", ".jsx": "JavaScript React", ".kt": "Kotlin",
	".m": "Objective-C", ".mm": "Objective-C++", ".php": "PHP", ".py": "Python",
	".rb": "Ruby", ".rs": "Rust", ".scala": "Scala", ".sh": "Shell",
	".sql": "SQL", ".swift": "Swift", ".ts": "TypeScript", ".tsx": "TypeScript React",
	".vue": "Vue", ".xml": "XML", ".yaml": "YAML", ".yml": "YAML",
}

var sourceMIMEs = []string{
	"text/x-", "application/x-sh", "application/javascript", "text/javascript",
	"application/typescript", "text/typescript",
}

func DetectSourceCode(fileName, mimeType string, data []byte) SourceCode {
	ext := strings.ToLower(filepath.Ext(fileName))
	if language, ok := sourceExtensions[ext]; ok {
		return SourceCode{IsSourceCode: true, Language: language, Confidence: 0.98}
	}

	lowerMIME := strings.ToLower(mimeType)
	for _, prefix := range sourceMIMEs {
		if strings.HasPrefix(lowerMIME, prefix) {
			return SourceCode{IsSourceCode: true, Language: languageFromMIME(lowerMIME), Confidence: 0.9}
		}
	}

	if LooksTextual(data) && hasSourceSignals(string(data[:min(len(data), 16*1024)])) {
		return SourceCode{IsSourceCode: true, Language: "Unknown", Confidence: 0.7}
	}

	return SourceCode{IsSourceCode: false, Confidence: 0}
}

func languageFromMIME(mimeType string) string {
	switch {
	case strings.Contains(mimeType, "go"):
		return "Go"
	case strings.Contains(mimeType, "python"):
		return "Python"
	case strings.Contains(mimeType, "javascript"):
		return "JavaScript"
	case strings.Contains(mimeType, "typescript"):
		return "TypeScript"
	case strings.Contains(mimeType, "java"):
		return "Java"
	default:
		return "Unknown"
	}
}

func hasSourceSignals(sample string) bool {
	lower := strings.ToLower(sample)
	signals := []string{
		"package ", "import ", "func ", "function ", "class ", "public static void main",
		"#include", "def ", "const ", "let ", "var ", "return ", "SELECT ", "FROM ",
	}
	hits := 0
	for _, signal := range signals {
		if strings.Contains(lower, strings.ToLower(signal)) {
			hits++
		}
	}
	return hits >= 2
}
