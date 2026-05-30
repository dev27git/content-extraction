package extract

import "testing"

func TestDetectSourceCodeByExtension(t *testing.T) {
	got := DetectSourceCode("handler.go", "text/plain", []byte("package app\nfunc main() {}\n"))
	if !got.IsSourceCode || got.Language != "Go" || got.Confidence < 0.9 {
		t.Fatalf("DetectSourceCode() = %#v, want Go source", got)
	}
}

func TestDetectSourceCodeBySignals(t *testing.T) {
	got := DetectSourceCode("snippet.txt", "text/plain", []byte("import os\n\ndef main():\n    return os.getcwd()\n"))
	if !got.IsSourceCode {
		t.Fatalf("DetectSourceCode() = %#v, want source", got)
	}
}
