package extract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReferenceFixtures(t *testing.T) {
	fixtures := filepath.Join("..", "testdata", "fixtures")

	pdfData := readFixture(t, fixtures, "sample-data.pdf")
	pdfResult, err := NewService(ServiceOptions{SLO: 600 * time.Millisecond}).Extract(t.Context(), Request{
		FileName: "sample-data.pdf",
		MIMEType: "application/pdf",
		Size:     int64(len(pdfData)),
		Data:     pdfData,
	})
	if err != nil {
		t.Fatalf("pdf extract: %v", err)
	}
	if len(pdfResult.Content) == 0 || !strings.Contains(pdfResult.Content[0], "SSN") {
		t.Fatalf("pdf content = %#v", firstN(pdfResult.Content, 5))
	}

	xlsxData := readFixture(t, fixtures, "mip-compliance-3mb.xlsx")
	xlsxResult, err := NewService(ServiceOptions{SLO: 600 * time.Millisecond}).Extract(t.Context(), Request{
		FileName: "mip-compliance-3mb.xlsx",
		MIMEType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		Size:     int64(len(xlsxData)),
		Data:     xlsxData,
	})
	if err != nil {
		t.Fatalf("xlsx extract: %v", err)
	}
	if len(xlsxResult.Content) < 1000 || !strings.Contains(xlsxResult.Content[1], "\t") {
		t.Fatalf("xlsx content shape = count %d first %#v", len(xlsxResult.Content), firstN(xlsxResult.Content, 5))
	}
	if len(xlsxResult.Metadata.MSIPLabels) != 1 || xlsxResult.Metadata.MSIPLabels[0] != "9253784A-FFF0-4868-A124-3923D6DFBE5F" {
		t.Fatalf("xlsx msipLabels = %#v", xlsxResult.Metadata.MSIPLabels)
	}

	docxData := readFixture(t, fixtures, "employee-info-rahul-prasad.docx")
	docxResult, err := NewService(ServiceOptions{SLO: 600 * time.Millisecond}).Extract(t.Context(), Request{
		FileName: "employee-info-rahul-prasad.docx",
		MIMEType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		Size:     int64(len(docxData)),
		Data:     docxData,
	})
	if err != nil {
		t.Fatalf("docx extract: %v", err)
	}
	docxJoined := strings.Join(firstN(docxResult.Content, 30), "\n")
	for _, want := range []string{"Employment Information Sheet", "Personal Information", "Father\u2019s Name:", "Home Phone:\t( )\tCell Phone:"} {
		if !strings.Contains(docxJoined, want) {
			t.Fatalf("docx content missing %q in first lines %#v", want, firstN(docxResult.Content, 30))
		}
	}
	if strings.Contains(docxJoined, "Personal\nInformation") || strings.Contains(docxJoined, "Father\u2019s\nName:") {
		t.Fatalf("docx content still split by text runs: %#v", firstN(docxResult.Content, 30))
	}

	imageData := readFixture(t, fixtures, "data-marketplace.png")
	imageResult, err := NewService(ServiceOptions{SLO: 600 * time.Millisecond, OCREnabled: false}).Extract(t.Context(), Request{
		FileName: "data-marketplace.png",
		MIMEType: "image/png",
		Size:     int64(len(imageData)),
		Data:     imageData,
	})
	if err != nil {
		t.Fatalf("image extract without OCR: %v", err)
	}
	if len(imageResult.Content) != 0 {
		t.Fatalf("image without OCR returned binary-looking content: %#v", firstN(imageResult.Content, 10))
	}
}

func TestReferenceImageOCRWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("tesseract"); err != nil {
		t.Skip("tesseract is not installed")
	}

	fixtures := filepath.Join("..", "testdata", "fixtures")
	imageData := readFixture(t, fixtures, "data-marketplace.png")
	result, err := NewService(ServiceOptions{
		SLO:        600 * time.Millisecond,
		OCREnabled: true,
		OCRCommand: "tesseract",
		OCRTimeout: 5 * time.Second,
	}).Extract(t.Context(), Request{
		FileName: "data-marketplace.png",
		MIMEType: "image/png",
		Size:     int64(len(imageData)),
		Data:     imageData,
	})
	if err != nil {
		t.Fatalf("image OCR extract: %v", err)
	}
	joined := strings.Join(result.Content, "\n")
	for _, want := range []string{"Promethium", "Publish to Data Marketplace", "Customer Usage Navigator"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("OCR content missing %q in first lines %#v", want, firstN(result.Content, 20))
		}
	}
}

func readFixture(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func firstN(values []string, n int) []string {
	if len(values) < n {
		return values
	}
	return values[:n]
}
