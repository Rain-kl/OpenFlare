// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package inbox_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedTestUsers(t *testing.T, conn *gorm.DB) (adminA, adminB, inactiveAdmin, normalUser uint64) {
	t.Helper()
	// Remove default seeded admin so test assertions are deterministic.
	require.NoError(t, conn.Where("username <> ?", "system").Delete(&fixtures.User{}).Error)

	users := []fixtures.User{
		{ID: 101, Username: "admin_a", Nickname: "Admin A", Password: "*", IsActive: true, IsAdmin: true},
		{ID: 102, Username: "admin_b", Nickname: "Admin B", Password: "*", IsActive: true, IsAdmin: true},
		{ID: 103, Username: "admin_off", Nickname: "Admin Off", Password: "*", IsActive: false, IsAdmin: true},
		{ID: 104, Username: "member", Nickname: "Member", Password: "*", IsActive: true, IsAdmin: false},
	}
	for i := range users {
		require.NoError(t, conn.Create(&users[i]).Error)
	}
	// Ensure boolean zero values override schema defaults on insert.
	require.NoError(t, conn.Table("w_users").Where("id = ?", 103).Update("is_active", false).Error)
	require.NoError(t, conn.Table("w_users").Where("id = ?", 104).Update("is_admin", false).Error)
	return 101, 102, 103, 104
}

func TestValidateInternalLink(t *testing.T) {
	valid := []string{"", "/nodes/detail?id=42", "/admin/tasks?tab=executions", "/nodes"}
	for _, link := range valid {
		assert.NoError(t, inbox.ValidateInternalLink(link), "expected valid link: %q", link)
	}

	invalid := []string{
		"https://example.com/nodes",
		"http://example.com",
		"//evil.com/path",
		"javascript:alert(1)",
		"/nodes\nSet-Cookie: a=b",
		"/nodes\\evil",
		"/nodes with space",
		"nodes/detail",
	}
	for _, link := range invalid {
		assert.Error(t, inbox.ValidateInternalLink(link), "expected invalid link: %q", link)
	}
}

func TestInboxLifecycleAndIsolation(t *testing.T) {
	var emitted atomic.Int64
	var active atomic.Bool
	listener.OnInboxMessageCreated(func(_ context.Context, _ listener.InboxMessageCreated) {
		if active.Load() {
			emitted.Add(1)
		}
	})

	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := context.Background()
		adminA, adminB, inactiveAdmin, normalUser := seedTestUsers(t, conn)
		emitted.Store(0)
		active.Store(true)
		t.Cleanup(func() { active.Store(false) })

		// Publish P1 message and verify deduplicated replay.
		res1, err := inbox.Publish(ctx, inbox.Message{
			EventID:  "evt-cpu-1",
			Source:   "node_observability",
			Priority: inbox.P1,
			Title:    "Node CPU critical",
			Content:  "NRT-02 CPU reached 94.2%",
			Link:     "/nodes/detail?id=42",
			LinkText: "View node",
		})
		require.NoError(t, err)
		assert.True(t, res1.Created)
		assert.Positive(t, res1.MessageID)
		assert.Equal(t, int64(1), emitted.Load())

		replay, err := inbox.Publish(ctx, inbox.Message{
			EventID:  "evt-cpu-1",
			Source:   "node_observability",
			Priority: inbox.P1,
			Title:    "Node CPU critical (replay)",
			Content:  "Duplicate",
		})
		require.NoError(t, err)
		assert.False(t, replay.Created)
		assert.Equal(t, res1.MessageID, replay.MessageID)
		assert.Equal(t, int64(1), emitted.Load())

		// Only active non-system admins receive the message.
		_, err = inbox.GetMessage(ctx, inactiveAdmin, res1.MessageID)
		assert.ErrorIs(t, err, inbox.ErrMessageNotFound)
		_, err = inbox.GetMessage(ctx, normalUser, res1.MessageID)
		assert.ErrorIs(t, err, inbox.ErrMessageNotFound)

		// Newly added admin does not backfill history.
		lateAdmin := fixtures.User{ID: 105, Username: "admin_late", Nickname: "Late Admin", Password: "*", IsActive: true, IsAdmin: true}
		require.NoError(t, conn.Create(&lateAdmin).Error)
		_, err = inbox.GetMessage(ctx, lateAdmin.ID, res1.MessageID)
		assert.ErrorIs(t, err, inbox.ErrMessageNotFound)
		lateSummary, err := inbox.GetSummary(ctx, lateAdmin.ID)
		require.NoError(t, err)
		assert.Equal(t, int64(0), lateSummary.UnreadCount)

		// GetMessage has no read side effect.
		itemA, err := inbox.GetMessage(ctx, adminA, res1.MessageID)
		require.NoError(t, err)
		assert.False(t, itemA.Read)

		// Mark read for adminA only; adminB remains unread.
		itemA, err = inbox.SetReadState(ctx, adminA, res1.MessageID, true)
		require.NoError(t, err)
		assert.True(t, itemA.Read)
		require.NotNil(t, itemA.ReadAt)
		firstReadAt := *itemA.ReadAt

		// Repeated read=true is idempotent (preserves original read_at).
		itemA2, err := inbox.SetReadState(ctx, adminA, res1.MessageID, true)
		require.NoError(t, err)
		assert.True(t, itemA2.Read)
		require.NotNil(t, itemA2.ReadAt)
		assert.True(t, firstReadAt.Equal(*itemA2.ReadAt))

		sumA, err := inbox.GetSummary(ctx, adminA)
		require.NoError(t, err)
		assert.Equal(t, int64(0), sumA.UnreadCount)

		sumB, err := inbox.GetSummary(ctx, adminB)
		require.NoError(t, err)
		assert.Equal(t, int64(1), sumB.UnreadCount)

		// Toggle back to unread for adminA.
		itemA, err = inbox.SetReadState(ctx, adminA, res1.MessageID, false)
		require.NoError(t, err)
		assert.False(t, itemA.Read)
		assert.Nil(t, itemA.ReadAt)

		// Publish P0 and P2 messages for batch upper-bound & filter testing.
		p0Res, err := inbox.Publish(ctx, inbox.Message{
			EventID:  "evt-outage-1",
			Source:   "service_availability",
			Priority: inbox.P0,
			Title:    "Global outage",
			Content:  "All ingress endpoints unavailable",
		})
		require.NoError(t, err)

		listBefore, err := inbox.ListMessages(ctx, adminA, inbox.ListFilter{Page: 1, PageSize: 20})
		require.NoError(t, err)
		assert.Equal(t, int64(2), listBefore.Total)
		assert.Equal(t, p0Res.MessageID, listBefore.MaxMessageID)
		assert.Equal(t, []string{"node_observability", "service_availability"}, listBefore.Sources)

		// Message arriving after list snapshot must not be marked by batch read with old MaxMessageID.
		p2Res, err := inbox.Publish(ctx, inbox.Message{
			EventID:  "evt-task-1",
			Source:   "task_execution",
			Priority: inbox.P2,
			Title:    "Cert renew failed",
			Content:  "Retries exhausted",
			Link:     "/admin/tasks?tab=executions",
			LinkText: "View tasks",
		})
		require.NoError(t, err)

		updated, err := inbox.MarkReadBatch(ctx, adminA, inbox.BatchReadRequest{
			Priority:     inbox.P0,
			MaxMessageID: listBefore.MaxMessageID,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), updated)

		p0After, err := inbox.GetMessage(ctx, adminA, p0Res.MessageID)
		require.NoError(t, err)
		assert.True(t, p0After.Read)

		p1After, err := inbox.GetMessage(ctx, adminA, res1.MessageID)
		require.NoError(t, err)
		assert.False(t, p1After.Read)

		p2After, err := inbox.GetMessage(ctx, adminA, p2Res.MessageID)
		require.NoError(t, err)
		assert.False(t, p2After.Read)

		// Batch read all up to listBefore.MaxMessageID leaves newer p2Res unread.
		updated, err = inbox.MarkReadBatch(ctx, adminA, inbox.BatchReadRequest{
			MaxMessageID: listBefore.MaxMessageID,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), updated)

		p2StillUnread, err := inbox.GetMessage(ctx, adminA, p2Res.MessageID)
		require.NoError(t, err)
		assert.False(t, p2StillUnread.Read)

		// Combined filter listing (UnreadOnly + Priority + Source) and source-scoped batch read.
		combined, err := inbox.ListMessages(ctx, adminB, inbox.ListFilter{
			UnreadOnly: true,
			Priority:   inbox.P2,
			Source:     "task_execution",
			Page:       1,
			PageSize:   10,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), combined.Total)
		assert.Equal(t, p2Res.MessageID, combined.Results[0].ID)

		updatedBySource, err := inbox.MarkReadBatch(ctx, adminB, inbox.BatchReadRequest{
			Source:       "task_execution",
			MaxMessageID: p2Res.MessageID,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), updatedBySource)

		// Retention cleanup deletes multiple batches of expired messages and their recipient rows.
		oldTime := time.Now().UTC().AddDate(0, 0, -91)
		var expiredIDs []uint64
		for i := range 5 {
			expRes, expErr := inbox.Publish(ctx, inbox.Message{
				EventID:  time.Now().UTC().Format("exp-") + string(rune('a'+i)),
				Source:   "node_observability",
				Priority: inbox.P3,
				Title:    "Old notice",
				Content:  "Expired content",
			})
			require.NoError(t, expErr)
			expiredIDs = append(expiredIDs, expRes.MessageID)
			require.NoError(t, conn.Table("w_inbox_messages").Where("id = ?", expRes.MessageID).Update("created_at", oldTime).Error)
		}

		deleted, err := inbox.CleanupExpired(ctx, time.Now().UTC().AddDate(0, 0, -90), 2)
		require.NoError(t, err)
		assert.Equal(t, int64(5), deleted)

		var remainingRecipients int64
		require.NoError(t, conn.Table("w_inbox_recipients").Where("message_id IN ?", expiredIDs).Count(&remainingRecipients).Error)
		assert.Equal(t, int64(0), remainingRecipients)

		_, err = inbox.GetMessage(ctx, adminB, p0Res.MessageID)
		require.NoError(t, err)
	})
}
