// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

type trendItem struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
	Size  int64  `json:"size"`
}

type distributionItem struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
	Size  int64  `json:"size"`
}

type fileStatsResponse struct {
	TotalCount int64              `json:"total_count"`
	TotalSize  int64              `json:"total_size"`
	Trend      []trendItem        `json:"trend"`
	Categories []distributionItem `json:"categories"`
	Types      []distributionItem `json:"types"`
}

func loadUploadStatsSummary(ctx context.Context) (fileStatsResponse, error) {
	stats, err := store.ListUploadStats(ctx)
	if err != nil {
		logger.ErrorF(ctx, "Failed to query upload statistics: %v", err)
		return fileStatsResponse{}, internalError(errQueryFileStatsFailed, err)
	}
	return aggregateUploadStats(stats, time.Now()), nil
}

func aggregateUploadStats(stats []model.UploadStat, now time.Time) fileStatsResponse {
	trendDates := make([]string, 0, fileStatsTrendDays)
	trendCountMap := make(map[string]int64, fileStatsTrendDays)
	trendSizeMap := make(map[string]int64, fileStatsTrendDays)
	for i := fileStatsTrendDays - 1; i >= 0; i-- {
		date := now.AddDate(0, 0, -i).Format("2006-01-02")
		trendDates = append(trendDates, date)
		trendCountMap[date] = 0
		trendSizeMap[date] = 0
	}

	categoriesList := categories()
	categoryMap := make(map[string]distributionItem, len(categoriesList))
	for _, cat := range categoriesList {
		categoryMap[cat] = distributionItem{Name: cat}
	}

	var (
		totalCount int64
		totalSize  int64
		types      []distributionItem
	)

	for _, stat := range stats {
		switch stat.Dimension {
		case model.UploadStatDimensionTotal:
			totalCount = stat.FileCount
			totalSize = stat.FileSize
		case model.UploadStatDimensionType:
			types = append(types, distributionItem{
				Name:  stat.StatKey,
				Count: stat.FileCount,
				Size:  stat.FileSize,
			})
		case model.UploadStatDimensionCategory:
			if item, ok := categoryMap[stat.StatKey]; ok {
				item.Count = stat.FileCount
				item.Size = stat.FileSize
				categoryMap[stat.StatKey] = item
			}
		case model.UploadStatDimensionTrend:
			if _, ok := trendCountMap[stat.StatKey]; ok {
				trendCountMap[stat.StatKey] = stat.FileCount
				trendSizeMap[stat.StatKey] = stat.FileSize
			}
		}
	}

	categoryItems := make([]distributionItem, 0, len(categoriesList))
	for _, cat := range categoriesList {
		categoryItems = append(categoryItems, categoryMap[cat])
	}

	trend := make([]trendItem, 0, len(trendDates))
	for _, date := range trendDates {
		trend = append(trend, trendItem{
			Date:  date,
			Count: trendCountMap[date],
			Size:  trendSizeMap[date],
		})
	}

	return fileStatsResponse{
		TotalCount: totalCount,
		TotalSize:  totalSize,
		Trend:      trend,
		Categories: categoryItems,
		Types:      types,
	}
}

// CountActiveUploads counts files included in upload statistics.
func CountActiveUploads(ctx context.Context) (int64, error) {
	return store.CountActiveUploads(ctx)
}
