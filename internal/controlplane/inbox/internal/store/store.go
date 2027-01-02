// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	messagesTable          = "w_inbox_messages"
	recipientsTable        = "w_inbox_recipients"
	recipientInsertBatch   = 100
)

// InsertMessageWithRecipients atomically inserts a deduplicated message and fans out recipient rows.
// When (source, event_id) already exists, created is false and the existing message ID is returned.
func InsertMessageWithRecipients(
	ctx context.Context,
	row *MessageRow,
	loadRecipientIDs func(context.Context) ([]uint64, error),
) (messageID uint64, created bool, err error) {
	err = db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		if conn == nil {
			return db.ErrDatabaseNotInitialized
		}
		res := conn.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "source"}, {Name: "event_id"}},
			DoNothing: true,
		}).Create(row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			var existing MessageRow
			if qErr := conn.Select("id").
				Where("source = ? AND event_id = ?", row.Source, row.EventID).
				First(&existing).Error; qErr != nil {
				return qErr
			}
			messageID = existing.ID
			created = false
			return nil
		}

		messageID = row.ID
		created = true
		if loadRecipientIDs == nil {
			return nil
		}
		recipientIDs, loadErr := loadRecipientIDs(txCtx)
		if loadErr != nil {
			return loadErr
		}
		if len(recipientIDs) == 0 {
			return nil
		}
		recipients := make([]RecipientRow, 0, len(recipientIDs))
		for _, uid := range recipientIDs {
			recipients = append(recipients, RecipientRow{
				UserID:    uid,
				MessageID: messageID,
			})
		}
		return conn.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "message_id"}},
			DoNothing: true,
		}).CreateInBatches(&recipients, recipientInsertBatch).Error
	})
	return messageID, created, err
}

// GetSummary returns the unread count and latest visible message ID for a user.
func GetSummary(ctx context.Context, userID uint64) (unreadCount int64, latestMessageID uint64, err error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, 0, db.ErrDatabaseNotInitialized
	}
	if err = conn.Table(recipientsTable).
		Where("user_id = ? AND read_at IS NULL", userID).
		Count(&unreadCount).Error; err != nil {
		return 0, 0, err
	}
	var latest struct {
		MaxID uint64 `gorm:"column:max_id"`
	}
	if err = conn.Table(recipientsTable).
		Select("COALESCE(MAX(message_id), 0) AS max_id").
		Where("user_id = ?", userID).
		Scan(&latest).Error; err != nil {
		return 0, 0, err
	}
	return unreadCount, latest.MaxID, nil
}

// ListMessages returns paginated messages visible to a user, along with total count, max message ID, and distinct sources.
func ListMessages(ctx context.Context, q ListQuery) (total int64, rows []MessageJoinRow, maxMessageID uint64, sources []string, err error) {
	conn := db.DB(ctx)
	if conn == nil {
		return 0, nil, 0, nil, db.ErrDatabaseNotInitialized
	}

	var latest struct {
		MaxID uint64 `gorm:"column:max_id"`
	}
	if err = conn.Table(recipientsTable).
		Select("COALESCE(MAX(message_id), 0) AS max_id").
		Where("user_id = ?", q.UserID).
		Scan(&latest).Error; err != nil {
		return 0, nil, 0, nil, err
	}
	maxMessageID = latest.MaxID

	sources = []string{}
	if err = conn.Table(messagesTable+" AS m").
		Joins("INNER JOIN "+recipientsTable+" AS r ON r.message_id = m.id").
		Where("r.user_id = ?", q.UserID).
		Distinct("m.source").
		Order("m.source ASC").
		Pluck("m.source", &sources).Error; err != nil {
		return 0, nil, 0, nil, err
	}

	base := conn.Table(messagesTable+" AS m").
		Joins("INNER JOIN "+recipientsTable+" AS r ON r.message_id = m.id").
		Where("r.user_id = ?", q.UserID)
	if q.UnreadOnly {
		base = base.Where("r.read_at IS NULL")
	}
	if q.Priority != "" {
		base = base.Where("m.priority = ?", q.Priority)
	}
	if q.Source != "" {
		base = base.Where("m.source = ?", q.Source)
	}

	if err = base.Count(&total).Error; err != nil {
		return 0, nil, 0, nil, err
	}

	offset := (q.Page - 1) * q.PageSize
	rows = []MessageJoinRow{}
	if err = base.
		Select("m.id, m.source, m.event_id, m.priority, m.title, m.content, m.link, m.link_text, m.created_at, r.read_at").
		Order("m.created_at DESC, m.id DESC").
		Offset(offset).
		Limit(q.PageSize).
		Scan(&rows).Error; err != nil {
		return 0, nil, 0, nil, err
	}
	// Guard against concurrent inserts between MAX(message_id) and the paged scan.
	for i := range rows {
		if rows[i].ID > maxMessageID {
			maxMessageID = rows[i].ID
		}
	}
	return total, rows, maxMessageID, sources, nil
}

// GetMessage loads a single inbox message if the user is a recipient.
func GetMessage(ctx context.Context, userID, messageID uint64) (MessageJoinRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return MessageJoinRow{}, db.ErrDatabaseNotInitialized
	}
	var row MessageJoinRow
	res := conn.Table(messagesTable+" AS m").
		Select("m.id, m.source, m.event_id, m.priority, m.title, m.content, m.link, m.link_text, m.created_at, r.read_at").
		Joins("INNER JOIN "+recipientsTable+" AS r ON r.message_id = m.id").
		Where("r.user_id = ? AND m.id = ?", userID, messageID).
		Limit(1).
		Scan(&row)
	if res.Error != nil {
		return MessageJoinRow{}, res.Error
	}
	if res.RowsAffected == 0 || row.ID == 0 {
		return MessageJoinRow{}, gorm.ErrRecordNotFound
	}
	return row, nil
}

// SetReadState idempotently updates read_at for a user's recipient row and returns the updated message.
func SetReadState(ctx context.Context, userID, messageID uint64, read bool, now time.Time) (MessageJoinRow, error) {
	var updated MessageJoinRow
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		if conn == nil {
			return db.ErrDatabaseNotInitialized
		}
		var recipient RecipientRow
		if qErr := conn.Where("user_id = ? AND message_id = ?", userID, messageID).First(&recipient).Error; qErr != nil {
			return qErr
		}
		if updateErr := applyReadStateUpdate(conn, userID, messageID, recipient.ReadAt, read, now); updateErr != nil {
			return updateErr
		}
		var loadErr error
		updated, loadErr = GetMessage(txCtx, userID, messageID)
		return loadErr
	})
	return updated, err
}

func applyReadStateUpdate(conn *gorm.DB, userID, messageID uint64, currentReadAt *time.Time, read bool, now time.Time) error {
	if read {
		if currentReadAt != nil {
			return nil
		}
		return conn.Table(recipientsTable).
			Where("user_id = ? AND message_id = ? AND read_at IS NULL", userID, messageID).
			Update("read_at", now).Error
	}
	if currentReadAt == nil {
		return nil
	}
	return conn.Table(recipientsTable).
		Where("user_id = ? AND message_id = ?", userID, messageID).
		Update("read_at", nil).Error
}

// MarkReadBatch marks all unread messages for userID matching the filter up to MaxMessageID as read.
func MarkReadBatch(ctx context.Context, q BatchReadQuery, now time.Time) (int64, error) {
	if q.MaxMessageID == 0 {
		return 0, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return 0, db.ErrDatabaseNotInitialized
	}
	updateQuery := conn.Table(recipientsTable).
		Where("user_id = ? AND read_at IS NULL AND message_id <= ?", q.UserID, q.MaxMessageID)
	if q.Priority != "" || q.Source != "" {
		sub := conn.Table(messagesTable).Select("id")
		if q.Priority != "" {
			sub = sub.Where("priority = ?", q.Priority)
		}
		if q.Source != "" {
			sub = sub.Where("source = ?", q.Source)
		}
		updateQuery = updateQuery.Where("message_id IN (?)", sub)
	}
	res := updateQuery.Update("read_at", now)
	return res.RowsAffected, res.Error
}

// DeleteExpiredBatch deletes up to batchSize messages created before cutoff along with their recipient rows.
func DeleteExpiredBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	var deleted int64
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		conn := db.DB(txCtx)
		if conn == nil {
			return db.ErrDatabaseNotInitialized
		}
		var ids []uint64
		if qErr := conn.Table(messagesTable).
			Where("created_at < ?", cutoff).
			Order("created_at ASC, id ASC").
			Limit(batchSize).
			Pluck("id", &ids).Error; qErr != nil {
			return qErr
		}
		if len(ids) == 0 {
			return nil
		}
		if dErr := conn.Table(recipientsTable).Where("message_id IN ?", ids).Delete(&RecipientRow{}).Error; dErr != nil {
			return dErr
		}
		res := conn.Table(messagesTable).Where("id IN ?", ids).Delete(&MessageRow{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected
		return nil
	})
	return deleted, err
}
