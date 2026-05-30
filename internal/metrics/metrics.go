package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	extractions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "content_extractions_total",
		Help: "Total content extraction requests.",
	}, []string{"mime_type", "status"})

	extractionDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "content_extraction_duration_seconds",
		Help:    "Content extraction duration in seconds.",
		Buckets: []float64{0.025, 0.05, 0.1, 0.25, 0.5, 0.6, 1, 2.5, 5, 10, 30, 60},
	}, []string{"mime_type", "status"})

	sloExceeded = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "content_extraction_slo_exceeded_total",
		Help: "Total extraction requests that exceeded the configured latency SLO.",
	}, []string{"mime_type"})
)

func RecordExtraction(mimeType, status string, duration time.Duration, exceeded bool) {
	if mimeType == "" {
		mimeType = "unknown"
	}
	extractions.WithLabelValues(mimeType, status).Inc()
	extractionDuration.WithLabelValues(mimeType, status).Observe(duration.Seconds())
	if exceeded {
		sloExceeded.WithLabelValues(mimeType).Inc()
	}
}
