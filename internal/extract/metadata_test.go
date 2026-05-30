package extract

import (
	"reflect"
	"testing"
)

func TestBuildMetadataForSourceCodeOverridesCategory(t *testing.T) {
	got := BuildMetadata(Request{
		FileName: "main.go",
		MIMEType: "text/plain",
		Size:     10,
	}, TikaMetadata{"category": {"Legal"}}, SourceCode{IsSourceCode: true, Language: "Go", Confidence: 0.98})

	if got.Category != "Product" || got.SubCategory != "SourceCode" {
		t.Fatalf("category = %q/%q, want Product/SourceCode", got.Category, got.SubCategory)
	}
}

func TestExtractMSIPLabelsNormalizesSensitivityMetadata(t *testing.T) {
	got := ExtractMSIPLabels(TikaMetadata{
		"MSIP_Label_Name":                {"Confidential"},
		"custom:sensitivity-label":       {"Internal; Restricted"},
		"MSIP_Label_GUID":                {"9253784A-FFF0-4868-A124-3923D6DFBE5F"},
		"MSIP_Label_Enabled":             {"True"},
		"MSIP_Label_Owner":               {"secops-compliance@concentricai.internal"},
		"Classification Domain":          {"MIP Label Classification"},
		"unrelated":                      {"ignored"},
		"MSIP_Label_ContentBits":         {"8"},
		"MSIP_Label_SetDate":             {"2026-05-30T00:00:00Z"},
		"MSIP_Label_Method":              {"Privileged"},
		"MSIP_Label_SiteId":              {"tenant-id"},
		"MSIP_Label_ActionId":            {"action-id"},
		"MSIP_Label_Name_UnexpectedCase": {"not-a-label-key"},
	})
	want := []string{"9253784A-FFF0-4868-A124-3923D6DFBE5F"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractMSIPLabels() = %#v, want %#v", got, want)
	}
}
