// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"  // Register GIF decoder for image.Decode
	_ "image/jpeg" // Register JPEG decoder for image.Decode
	_ "image/png"  // Register PNG decoder for image.Decode
	"io"
	"slices"
	"strings"

	"github.com/deepteams/webp"
	_ "golang.org/x/image/webp" // Register WebP decoder for image.Decode
)

const (
	// These are persisted counter keys, not display labels. Keep existing keys
	// stable; the frontend translates their presentation independently.
	catImage    = "图片"
	catVideo    = "视频"
	catAudio    = "音频"
	catDocument = "文档"
	catArchive  = "压缩包"
	catOther    = "其他"

	webpQualityLow    float32 = 60
	webpQualityMedium float32 = 75
	webpQualityHigh   float32 = 85
	webpMethod                = 4
)

func isImageExtension(ext string) bool {
	return slices.Contains([]string{"jpg", "jpeg", "png", "webp", "gif"}, strings.ToLower(ext))
}

func isArchiveExtension(ext string) bool {
	return slices.Contains([]string{"zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz"}, strings.ToLower(ext))
}

func isDocumentExtension(ext string) bool {
	return slices.Contains([]string{"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "md", "csv", "json", "yaml", "yml", "xml"}, strings.ToLower(ext))
}

func isImageFile(mimeType, ext string) bool {
	return strings.HasPrefix(strings.ToLower(mimeType), "image/") || isImageExtension(ext)
}

func normalizeImageQuality(quality string) string {
	switch strings.ToLower(quality) {
	case imageQualityLow, imageQualityMedium, imageQualityHigh:
		return strings.ToLower(quality)
	default:
		return imageQualityOrigin
	}
}

func compressImageToWebP(srcReader io.Reader, quality string) ([]byte, error) {
	img, format, err := image.Decode(srcReader)
	if err != nil {
		return nil, fmt.Errorf("failed to decode image (format: %s): %w", format, err)
	}

	var qualityScore float32
	switch strings.ToLower(quality) {
	case imageQualityLow:
		qualityScore = webpQualityLow
	case imageQualityMedium:
		qualityScore = webpQualityMedium
	case imageQualityHigh, "":
		qualityScore = webpQualityHigh
	default:
		qualityScore = webpQualityHigh
	}

	var buf bytes.Buffer
	err = webp.Encode(&buf, img, &webp.EncoderOptions{
		Quality: qualityScore,
		Method:  webpMethod,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode WebP: %w", err)
	}

	return buf.Bytes(), nil
}

func categories() []string {
	return []string{catImage, catVideo, catAudio, catDocument, catArchive, catOther}
}

func getFileCategory(mimeType, ext string) string {
	mimeType = strings.ToLower(mimeType)
	ext = strings.ToLower(ext)

	if isImageFile(mimeType, ext) {
		return catImage
	}
	if strings.HasPrefix(mimeType, "video/") {
		return catVideo
	}
	if strings.HasPrefix(mimeType, "audio/") {
		return catAudio
	}
	if isArchiveExtension(ext) || strings.Contains(mimeType, "zip") || strings.Contains(mimeType, "tar") || strings.Contains(mimeType, "gzip") {
		return catArchive
	}
	if isDocumentExtension(ext) || strings.HasPrefix(mimeType, "text/") || mimeType == "application/pdf" {
		return catDocument
	}
	return catOther
}
