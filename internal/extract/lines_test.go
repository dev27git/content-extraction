package extract

import (
	"reflect"
	"testing"
)

func TestSplitLinesPreservesOrderAndDropsEmptyLines(t *testing.T) {
	got := SplitLines(" first \n\nsecond\r\n\tthird\t\n")
	want := []string{"first", "second", "third"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SplitLines() = %#v, want %#v", got, want)
	}
}
