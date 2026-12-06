// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nettools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"gorm.io/gorm"
)

// GetNetIntelStatus returns status of all NetIntel dataset files and runtime switches.
func GetNetIntelStatus(ctx context.Context) (*NetIntelStatusResponse, error) {
	caidaEnabled := false
	autoProbe := true
	caidaCfg, caidaErr := settings.GetSystemConfigByKey(ctx, model.ConfigKeyNetIntelCAIDAEnabled)
	if caidaErr == nil {
		caidaEnabled = strings.EqualFold(strings.TrimSpace(caidaCfg.Value), "true")
	} else if !errors.Is(caidaErr, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[NetTools] read CAIDA switch failed: %v", caidaErr)
	}
	autoProbeCfg, autoProbeErr := settings.GetSystemConfigByKey(ctx, model.ConfigKeyNetIntelAutoProbeEnabled)
	if autoProbeErr == nil && strings.TrimSpace(autoProbeCfg.Value) != "" {
		autoProbe = !strings.EqualFold(strings.TrimSpace(autoProbeCfg.Value), "false")
	} else if autoProbeErr != nil && !errors.Is(autoProbeErr, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[NetTools] read auto-probe switch failed: %v", autoProbeErr)
	}
	datasets := netintel.Statuses()
	if datasets == nil {
		datasets = []pkgnetintel.DatasetFileStatus{}
	}
	return &NetIntelStatusResponse{
		DataDir:      netintel.DataDir(),
		Datasets:     datasets,
		CAIDAEnabled: caidaEnabled,
		AutoProbe:    autoProbe,
		Attribution:  attributionBGPTools,
	}, nil
}

// TriggerNetIntelSync enqueues a background NetIntel sync task (or runs synchronously when Asynq is disabled).
func TriggerNetIntelSync(ctx context.Context, force bool) (*TriggerSyncResponse, error) {
	if task.AsynqClient != nil && task.GetTaskMeta(netintel.TaskTypeNetIntelSync) != nil {
		payloadBytes, _ := json.Marshal(netintel.SyncPayload{Force: force})
		taskID, err := task.DispatchTask(ctx, netintel.TaskTypeNetIntelSync, payloadBytes, "manual")
		if err == nil {
			return &TriggerSyncResponse{
				TaskID: taskID,
				Mode:   "queued",
			}, nil
		}
		logger.WarnF(ctx, "[NetTools] enqueue of_netintel_sync failed, falling back to inline sync: %v", err)
	}
	summary, err := netintel.SyncDatasets(ctx, force)
	if err != nil {
		return nil, err
	}
	return &TriggerSyncResponse{
		Mode:    "inline",
		Summary: summary,
	}, nil
}
