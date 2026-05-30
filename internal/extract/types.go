package extract

import "time"

type Request struct {
	FileName string
	MIMEType string
	Size     int64
	Data     []byte
}

type Result struct {
	Content     []string
	ContentHash string
	Metadata    Metadata
	SourceCode  SourceCode
	Duration    time.Duration
	SLOExceeded bool
}

type Metadata struct {
	Category    string   `json:"category"`
	SubCategory string   `json:"subCategory"`
	MSIPLabels  []string `json:"msipLabels"`
	MIMEType    string   `json:"mimeType"`
	FileName    string   `json:"fileName"`
	SizeBytes   int64    `json:"sizeBytes"`
}

type SourceCode struct {
	IsSourceCode bool    `json:"isSourceCode"`
	Language     string  `json:"language,omitempty"`
	Confidence   float64 `json:"confidence"`
}

type TikaMetadata map[string][]string
