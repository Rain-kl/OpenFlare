// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upgrade

import (
	"context"
	"errors"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReconcileSequential41To43AndPendingNotices(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.1.0",
		Title:       "OpenFlare 4.1.0",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
		IsApplied:   true,
		IsConfirmed: true,
	}).Error)
	// Insert out of order (4.10.0 before 4.2.0) to verify SemVer ordering beats lexical order.
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.10.0",
		Title:       "OpenFlare 4.10.0",
		Summary:     "Tenth minor release",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.3.0",
		Title:       "OpenFlare 4.3.0",
		Summary:     "Edge compute and mesh",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.2.0",
		Title:       "OpenFlare 4.2.0",
		Summary:     "SmartDNS release",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
	}).Error)

	reg := NewRegistry()
	var executed []string
	for _, ver := range []string{"4.2.0", "4.3.0", "4.10.0"} {
		v := ver
		require.NoError(t, reg.Register(Step{
			Version:     v,
			Description: "test step " + v,
			Run: func(context.Context) error {
				executed = append(executed, v)
				return nil
			},
		}))
	}

	report, err := Reconcile(ctx, Options{
		BuildVersion: "v4.10.0",
		Registry:     reg,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"4.2.0", "4.3.0", "4.10.0"}, executed)
	assert.Equal(t, []string{"4.2.0", "4.3.0", "4.10.0"}, report.AppliedVersions)
	assert.Equal(t, "4.10.0", report.CurrentVersion)

	// Re-running Reconcile must be a strict no-op.
	executed = nil
	secondReport, err := Reconcile(ctx, Options{
		BuildVersion: "v4.10.0",
		Registry:     reg,
	})
	require.NoError(t, err)
	assert.Empty(t, executed)
	assert.Empty(t, secondReport.AppliedVersions)

	// Admin sees consolidated upgrade path from 4.1.0 -> 4.10.0 with 4.2.0, 4.3.0, 4.10.0.
	adminPending, err := ListPendingNotices(ctx, 1, true)
	require.NoError(t, err)
	assert.Equal(t, "4.1.0", adminPending.FromVersion)
	assert.Equal(t, "4.10.0", adminPending.CurrentVersion)
	require.Len(t, adminPending.Notices, 3)
	assert.Equal(t, "4.2.0", adminPending.Notices[0].Version)
	assert.Equal(t, "4.3.0", adminPending.Notices[1].Version)
	assert.Equal(t, "4.10.0", adminPending.Notices[2].Version)

	// Non-admin user does not see admin-scoped upgrade notices.
	userPending, err := ListPendingNotices(ctx, 2, false)
	require.NoError(t, err)
	assert.Empty(t, userPending.Notices)
}

func TestReconcileFailsFastAndResumesFromBreakpoint(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.1.0",
		IsApplied:   true,
		IsConfirmed: true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version: "4.2.0",
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version: "4.3.0",
	}).Error)

	reg := NewRegistry()
	var executed []string
	fail43 := true
	require.NoError(t, reg.Register(Step{
		Version: "4.2.0",
		Run: func(context.Context) error {
			executed = append(executed, "4.2.0")
			return nil
		},
	}))
	require.NoError(t, reg.Register(Step{
		Version: "4.3.0",
		Run: func(context.Context) error {
			executed = append(executed, "4.3.0")
			if fail43 {
				return errors.New("boom during 4.3 migration")
			}
			return nil
		},
	}))

	_, err := Reconcile(ctx, Options{BuildVersion: "dev", Registry: reg})
	require.Error(t, err)
	assert.Equal(t, []string{"4.2.0", "4.3.0"}, executed)

	var v42, v43 model.AppVersion
	require.NoError(t, dbConn.Where("version = ?", "4.2.0").First(&v42).Error)
	require.NoError(t, dbConn.Where("version = ?", "4.3.0").First(&v43).Error)
	assert.True(t, v42.IsApplied)
	assert.False(t, v43.IsApplied)
	assert.Contains(t, v43.ApplyError, "boom during 4.3 migration")

	// Next restart resumes strictly at 4.3.0 without re-running 4.2.0.
	executed = nil
	fail43 = false
	report, err := Reconcile(ctx, Options{BuildVersion: "dev", Registry: reg})
	require.NoError(t, err)
	assert.Equal(t, []string{"4.3.0"}, executed)
	assert.Equal(t, []string{"4.3.0"}, report.AppliedVersions)

	require.NoError(t, dbConn.Where("version = ?", "4.3.0").First(&v43).Error)
	assert.True(t, v43.IsApplied)
	assert.Empty(t, v43.ApplyError)
}

func TestReconcileBuildCeilingAndCanaryBehavior(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, dbConn.Create(&model.AppVersion{Version: "4.2.0"}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{Version: "4.3.0"}).Error)

	// Stable 4.2.0 binary skips 4.3.0.
	report, err := Reconcile(ctx, Options{BuildVersion: "v4.2.0", Registry: NewRegistry()})
	require.NoError(t, err)
	assert.Equal(t, []string{"4.2.0"}, report.AppliedVersions)
	assert.Equal(t, []string{"4.3.0"}, report.SkippedFuture)

	// Canary build applies 4.3.0 shipped in the binary.
	canaryReport, err := Reconcile(ctx, Options{BuildVersion: "v4.2.1-canary.12", Registry: NewRegistry()})
	require.NoError(t, err)
	assert.Equal(t, []string{"4.3.0"}, canaryReport.AppliedVersions)
}

func TestConsentNoticeAdminAndAllUsersIsolation(t *testing.T) {
	dbConn, _, cleanup := testhelper.SetupTestEnvironment(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:     "4.2.0",
		Title:       "Admin Release",
		NoticeKind:  model.AppVersionNoticeUpgrade,
		NoticeScope: model.AppVersionScopeAdmin,
		IsApplied:   true,
	}).Error)
	require.NoError(t, dbConn.Create(&model.AppVersion{
		Version:        "4.3.0",
		Title:          "Privacy License Update",
		Summary:        "Please accept the updated terms.",
		NoticeKind:     model.AppVersionNoticeConsent,
		NoticeScope:    model.AppVersionScopeAllUsers,
		RequireConsent: true,
		IsApplied:      true,
	}).Error)

	// Non-admin user sees only the all_users consent notice.
	user10Pending, err := ListPendingNotices(ctx, 10, false)
	require.NoError(t, err)
	require.Len(t, user10Pending.Notices, 1)
	assert.Equal(t, "4.3.0", user10Pending.Notices[0].Version)

	// Non-admin cannot confirm admin-scoped notices.
	err = ConfirmNotices(ctx, 10, false, ConfirmNoticesRequest{Versions: []string{"4.2.0"}, Accepted: true})
	require.ErrorIs(t, err, ErrNoticeForbidden)

	// Consent notice requires accepted=true.
	err = ConfirmNotices(ctx, 10, false, ConfirmNoticesRequest{Versions: []string{"4.3.0"}, Accepted: false})
	require.ErrorIs(t, err, ErrConsentRequired)

	// User 10 accepts 4.3.0 -> cleared for user 10, still pending for user 11.
	require.NoError(t, ConfirmNotices(ctx, 10, false, ConfirmNoticesRequest{Versions: []string{"4.3.0"}, Accepted: true}))
	user10After, err := ListPendingNotices(ctx, 10, false)
	require.NoError(t, err)
	assert.Empty(t, user10After.Notices)

	user11Pending, err := ListPendingNotices(ctx, 11, false)
	require.NoError(t, err)
	require.Len(t, user11Pending.Notices, 1)

	// Admin confirms 4.2.0 -> clears globally for all admins, leaving 4.3.0 per-user.
	require.NoError(t, ConfirmNotices(ctx, 1, true, ConfirmNoticesRequest{Versions: []string{"4.2.0"}, Accepted: true}))
	admin2Pending, err := ListPendingNotices(ctx, 2, true)
	require.NoError(t, err)
	require.Len(t, admin2Pending.Notices, 1)
	assert.Equal(t, "4.3.0", admin2Pending.Notices[0].Version)

	history, err := ListVersionUpgrades(ctx)
	require.NoError(t, err)
	require.Len(t, history.Items, 2)
	assert.Equal(t, "4.3.0", history.Items[0].Version)
	assert.Equal(t, int64(1), history.Items[0].AckCount)
	assert.True(t, history.Items[1].IsConfirmed)
	assert.Equal(t, uint64(1), history.Items[1].ConfirmedBy)
}
