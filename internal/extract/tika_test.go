package extract

import "testing"

func TestParseTikaMetadataHandlesMixedValues(t *testing.T) {
	got, err := parseTikaMetadata(`{"author":"Ada","tags":["one","two"],"pages":3}`)
	if err != nil {
		t.Fatalf("parseTikaMetadata() error = %v", err)
	}
	if got["author"][0] != "Ada" || got["tags"][1] != "two" || got["pages"][0] != "3" {
		t.Fatalf("parseTikaMetadata() = %#v, want mixed metadata values", got)
	}
}

func TestParseTikaRecursiveMetadataReturnsTextAndMetadata(t *testing.T) {
	gotText, gotMeta, err := parseTikaRecursiveMetadata(`[{"X-TIKA:content":"first\nsecond","Content-Type":"application/pdf","MSIP_Label_Name":"Confidential"}]`)
	if err != nil {
		t.Fatalf("parseTikaRecursiveMetadata() error = %v", err)
	}
	if gotText != "first\nsecond" || gotMeta["Content-Type"][0] != "application/pdf" || gotMeta["MSIP_Label_Name"][0] != "Confidential" {
		t.Fatalf("parseTikaRecursiveMetadata() text=%q meta=%#v", gotText, gotMeta)
	}
}
