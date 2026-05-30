package extract

import "testing"

func TestNormalizeMIMEOverridesGenericUploadForText(t *testing.T) {
	got := NormalizeMIME("notes.txt", "application/octet-stream", []byte("hello\nworld\n"))
	if got != "text/plain; charset=utf-8" {
		t.Fatalf("NormalizeMIME() = %q, want text/plain", got)
	}
}

func TestUseNativePathForJSON(t *testing.T) {
	req := Request{FileName: "payload.json", MIMEType: "application/json", Data: []byte(`{"a":1}`)}
	if !useNativePath(req, SourceCode{}) {
		t.Fatalf("useNativePath() = false, want true for textual JSON")
	}
}
