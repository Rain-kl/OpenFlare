// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package config_version

import (
	"fmt"
	"strings"
)

func normalizePEM(content string) string {
	return strings.TrimSpace(content) + "\n"
}

func certificateCertFileName(id uint) string {
	return fmt.Sprintf("%d.crt", id)
}

func dedupeSupportFiles(files []SupportFile) []SupportFile {
	if len(files) == 0 {
		return nil
	}
	unique := make(map[string]SupportFile, len(files))
	for _, file := range files {
		unique[file.Path] = file
	}
	result := make([]SupportFile, 0, len(unique))
	for _, file := range unique {
		result = append(result, file)
	}
	return result
}
