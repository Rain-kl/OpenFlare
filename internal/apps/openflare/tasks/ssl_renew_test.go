// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupSSLRenewTestDB(t *testing.T) func() {
	t.Helper()

	task.RegisterTaskMeta(tls.SSLSingleRenewMeta)

	_, mr, cleanup := testhelper.SetupTestEnvironment(t)
	require.NoError(t, db.DB(nil).AutoMigrate(&fixtures.TLSCertificate{}, &model.TaskExecution{}))

	// 测试显式注入 miniredis 客户端，避免依赖本地 Redis 实例。
	oldClient := task.AsynqClient
	task.AsynqClient = asynq.NewClient(asynq.RedisClientOpt{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = task.AsynqClient.Close()
		task.AsynqClient = oldClient
	})

	oldSecret := config.Config.App.SessionSecret
	config.Config.App.SessionSecret = "test_session_secret_for_ssl_renew"
	return func() {
		config.Config.App.SessionSecret = oldSecret
		cleanup()
	}
}

func TestRunSSLRenewJobTriggersDueCertificates(t *testing.T) {
	cleanup := setupSSLRenewTestDB(t)
	defer cleanup()
	ctx := context.Background()

	restore := tls.SetObtainCertificateFuncForTest(func(ctx context.Context, cert *cpcert.TLSCertificate) error {
		return nil
	})
	defer restore()

	now := time.Now().UTC()
	due := &cpcert.TLSCertificate{
		Name:          "due-cert",
		Provider:      "acme",
		AutoRenew:     true,
		ApplyStatus:   "ready",
		PrimaryDomain: "due.example.com",
		CertPEM:       " ",
		KeyPEM:        " ",
		NotAfter:      now.Add(2 * 24 * time.Hour),
	}
	fresh := &cpcert.TLSCertificate{
		Name:          "fresh-cert",
		Provider:      "acme",
		AutoRenew:     true,
		ApplyStatus:   "ready",
		PrimaryDomain: "fresh.example.com",
		CertPEM:       " ",
		KeyPEM:        " ",
		NotAfter:      now.Add(30 * 24 * time.Hour),
	}
	require.NoError(t, cpcert.CreateCertificate(ctx, due))
	require.NoError(t, cpcert.CreateCertificate(ctx, fresh))

	require.NoError(t, RunSSLRenewJob(ctx))

	renewed, err := cpcert.GetCertificateByID(ctx, due.ID)
	require.NoError(t, err)
	assert.Equal(t, "applying", renewed.ApplyStatus)

	unchanged, err := cpcert.GetCertificateByID(ctx, fresh.ID)
	require.NoError(t, err)
	assert.Equal(t, "ready", unchanged.ApplyStatus)
}
