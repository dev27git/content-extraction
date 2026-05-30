package extract

import "testing"

func TestHashLinesUsesNewlineJoinedSHA256(t *testing.T) {
	got := HashLines([]string{"alpha", "beta"})
	want := "sha256:bbfb79e82216bd2db1ad2c507d44ddf80aeb12f64f9562056afe93aad43154d9"
	if got != want {
		t.Fatalf("HashLines() = %q, want %q", got, want)
	}
}
