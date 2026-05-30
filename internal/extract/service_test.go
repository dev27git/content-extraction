package extract

import (
	"context"
	"testing"
	"time"
)

func TestServiceExtractUsesNativePathForSourceCode(t *testing.T) {
	svc := NewService(ServiceOptions{Tika: NewTikaClient("http://127.0.0.1:1"), SLO: 600 * time.Millisecond})

	got, err := svc.Extract(context.Background(), Request{
		FileName: "main.go",
		MIMEType: "text/plain",
		Size:     28,
		Data:     []byte("package main\n\nfunc main() {}\n"),
	})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if len(got.Content) != 2 || got.Metadata.Category != "Product" || got.Metadata.SubCategory != "SourceCode" {
		t.Fatalf("Extract() = %#v, want source-code metadata and lines", got)
	}
}

func TestServiceExtractUsesTikaFallback(t *testing.T) {
	svc := NewService(ServiceOptions{
		Tika: fakeTika{
			text: "first\nsecond\n",
			meta: TikaMetadata{"category": {"Finance"}, "MSIP_Label_GUID": {"9253784A-FFF0-4868-A124-3923D6DFBE5F"}},
		},
		SLO:         600 * time.Millisecond,
		UseTika:     true,
		TikaTimeout: 600 * time.Millisecond,
	})
	got, err := svc.Extract(context.Background(), Request{
		FileName: "report.pdf",
		MIMEType: "application/pdf",
		Size:     4,
		Data:     []byte("%PDF"),
	})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if len(got.Content) != 2 || got.Metadata.Category != "Finance" || len(got.Metadata.MSIPLabels) != 1 {
		t.Fatalf("Extract() = %#v, want tika metadata and lines", got)
	}
}

func TestServiceExtractPrefersTikaForPDF(t *testing.T) {
	svc := NewService(ServiceOptions{
		Tika: fakeTika{
			text: "sample.pdf\nSSN gender birthdate\n172-32-1176 m 4/21/1958\n",
			meta: TikaMetadata{"Content-Type": {"application/pdf"}},
		},
		SLO:         600 * time.Millisecond,
		UseTika:     true,
		TikaTimeout: 600 * time.Millisecond,
	})

	got, err := svc.Extract(context.Background(), Request{
		FileName: "sample.pdf",
		MIMEType: "application/pdf",
		Size:     4,
		Data:     []byte("%PDF"),
	})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if len(got.Content) != 2 || got.Content[0] != "SSN gender birthdate" || got.Content[1] != "172-32-1176 m 4/21/1958" {
		t.Fatalf("content = %#v, want PDF lines from tika", got.Content)
	}
	if got.Metadata.SubCategory != "General" {
		t.Fatalf("subcategory = %q, want General", got.Metadata.SubCategory)
	}
}

type fakeTika struct {
	text string
	meta TikaMetadata
	err  error
}

func (f fakeTika) Extract(context.Context, Request) (string, TikaMetadata, error) {
	return f.text, f.meta, f.err
}
