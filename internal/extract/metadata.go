package extract

import (
	"sort"
	"strings"
)

func BuildMetadata(req Request, tikaMeta TikaMetadata, source SourceCode) Metadata {
	metadata := Metadata{
		Category:    "Document",
		SubCategory: "General",
		MSIPLabels:  ExtractMSIPLabels(tikaMeta),
		MIMEType:    req.MIMEType,
		FileName:    req.FileName,
		SizeBytes:   req.Size,
	}

	if source.IsSourceCode {
		metadata.Category = "Product"
		metadata.SubCategory = "SourceCode"
		return metadata
	}

	if category := firstMetadataValue(tikaMeta, "category", "dc:subject", "subject"); category != "" {
		metadata.Category = category
	}
	if subCategory := firstMetadataValue(tikaMeta, "subcategory", "sub-category"); subCategory != "" {
		metadata.SubCategory = subCategory
	}

	return metadata
}

func ExtractMSIPLabels(meta TikaMetadata) []string {
	seen := map[string]struct{}{}
	for key, values := range meta {
		normalizedKey := strings.ToLower(key)
		if !isMSIPLabelIDKey(normalizedKey) {
			continue
		}
		for _, value := range values {
			for _, part := range strings.Split(value, ";") {
				label := strings.TrimSpace(part)
				if label == "" {
					continue
				}
				seen[label] = struct{}{}
			}
		}
	}

	labels := make([]string, 0, len(seen))
	for label := range seen {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return labels
}

func isMSIPLabelIDKey(normalizedKey string) bool {
	normalizedKey = strings.ToLower(normalizedKey)
	token := normalizedMetadataKey(normalizedKey)
	if strings.Contains(normalizedKey, "enabled") ||
		strings.Contains(normalizedKey, "owner") ||
		strings.Contains(normalizedKey, "site") ||
		strings.Contains(normalizedKey, "method") ||
		strings.Contains(normalizedKey, "setdate") ||
		strings.Contains(normalizedKey, "contentbits") ||
		strings.Contains(normalizedKey, "action") ||
		strings.Contains(normalizedKey, "name") {
		return false
	}

	switch token {
	case "msip_label_guid", "msip_label_id", "label_guid", "label_id", "sensitivity_label_id", "classification_label_id":
		return true
	default:
		return strings.HasSuffix(token, "_label_guid") ||
			strings.HasSuffix(token, "_label_id")
	}
}

func normalizedMetadataKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.NewReplacer("-", "_", ":", "_", ".", "_", " ", "_").Replace(key)
	for strings.Contains(key, "__") {
		key = strings.ReplaceAll(key, "__", "_")
	}
	return strings.Trim(key, "_")
}

func firstMetadataValue(meta TikaMetadata, keys ...string) string {
	for _, target := range keys {
		for key, values := range meta {
			if strings.EqualFold(key, target) && len(values) > 0 {
				return strings.TrimSpace(values[0])
			}
		}
	}
	return ""
}
