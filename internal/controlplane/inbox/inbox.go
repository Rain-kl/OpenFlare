// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package inbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/inbox/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"gorm.io/gorm"
)

// Publish persists a deduplicated inbox message and fans out recipients to all active admins.
// Replaying the same (Source, EventID) returns Created=false without duplicating recipients or emitting events.
func Publish(ctx context.Context, msg Message) (PublishResult, error) {
	normalized, err := normalizeMessage(msg)
	if err != nil {
		return PublishResult{}, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}

	now := time.Now().UTC()
	row := &store.MessageRow{
		Source:    normalized.Source,
		EventID:   normalized.EventID,
		Priority:  string(normalized.Priority),
		Title:     normalized.Title,
		Content:   normalized.Content,
		Link:      normalized.Link,
		LinkText:  normalized.LinkText,
		CreatedAt: now,
	}

	messageID, created, err := store.InsertMessageWithRecipients(ctx, row, identity.ListActiveAdminIDs)
	if err != nil {
		return PublishResult{}, err
	}
	if created {
		listener.EmitInboxMessageCreated(ctx, listener.InboxMessageCreated{
			MessageID: messageID,
			Source:    row.Source,
			EventID:   row.EventID,
			Priority:  row.Priority,
			Title:     row.Title,
			Content:   row.Content,
			Link:      row.Link,
			LinkText:  row.LinkText,
			CreatedAt: row.CreatedAt,
		})
	}
	return PublishResult{MessageID: messageID, Created: created}, nil
}

// GetSummary returns the unread count and latest visible message ID for the given administrator.
func GetSummary(ctx context.Context, userID uint64) (Summary, error) {
	if userID == 0 {
		return Summary{}, nil
	}
	unread, latestID, err := store.GetSummary(ctx, userID)
	if err != nil {
		return Summary{}, err
	}
	return Summary{
		UnreadCount:     unread,
		LatestMessageID: latestID,
	}, nil
}

// ListMessages returns paginated inbox messages visible to the given administrator.
func ListMessages(ctx context.Context, userID uint64, filter ListFilter) (ListResult, error) {
	var priority string
	if filter.Priority != "" {
		parsed, ok := ParsePriority(string(filter.Priority))
		if !ok {
			return ListResult{}, fmt.Errorf("%w: invalid priority %q", ErrInvalidFilter, filter.Priority)
		}
		priority = string(parsed)
	}

	page := filter.Page
	if page < 1 {
		page = defaultPage
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = defaultPageSize
	}
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	total, rows, maxID, sources, err := store.ListMessages(ctx, store.ListQuery{
		UserID:     userID,
		UnreadOnly: filter.UnreadOnly,
		Priority:   priority,
		Source:     strings.TrimSpace(filter.Source),
		Page:       page,
		PageSize:   pageSize,
	})
	if err != nil {
		return ListResult{}, err
	}

	items := make([]MessageItem, 0, len(rows))
	for i := range rows {
		items = append(items, toMessageItem(rows[i]))
	}
	return ListResult{
		Total:        total,
		Results:      items,
		MaxMessageID: maxID,
		Sources:      sources,
	}, nil
}

// GetMessage returns a single inbox message for the given administrator without altering read state.
func GetMessage(ctx context.Context, userID, messageID uint64) (MessageItem, error) {
	row, err := store.GetMessage(ctx, userID, messageID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return MessageItem{}, ErrMessageNotFound
		}
		return MessageItem{}, err
	}
	return toMessageItem(row), nil
}

// SetReadState idempotently marks a message read or unread for the given administrator.
func SetReadState(ctx context.Context, userID, messageID uint64, read bool) (MessageItem, error) {
	row, err := store.SetReadState(ctx, userID, messageID, read, time.Now().UTC())
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return MessageItem{}, ErrMessageNotFound
		}
		return MessageItem{}, err
	}
	return toMessageItem(row), nil
}

// MarkReadBatch marks matching unread messages up to MaxMessageID as read for the given administrator.
func MarkReadBatch(ctx context.Context, userID uint64, req BatchReadRequest) (int64, error) {
	var priority string
	if req.Priority != "" {
		parsed, ok := ParsePriority(string(req.Priority))
		if !ok {
			return 0, fmt.Errorf("%w: invalid priority %q", ErrInvalidFilter, req.Priority)
		}
		priority = string(parsed)
	}
	if req.MaxMessageID == 0 {
		return 0, nil
	}
	return store.MarkReadBatch(ctx, store.BatchReadQuery{
		UserID:       userID,
		Priority:     priority,
		Source:       strings.TrimSpace(req.Source),
		MaxMessageID: req.MaxMessageID,
	}, time.Now().UTC())
}

// CleanupExpired removes inbox messages created before cutoff and their recipient rows in batches.
func CleanupExpired(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if batchSize <= 0 {
		batchSize = defaultCleanupBatch
	}
	var total int64
	for {
		deleted, err := store.DeleteExpiredBatch(ctx, cutoff, batchSize)
		if err != nil {
			return total, err
		}
		if deleted == 0 {
			return total, nil
		}
		total += deleted
		if deleted < int64(batchSize) {
			return total, nil
		}
	}
}

func normalizeMessage(msg Message) (Message, error) {
	msg.Source = strings.TrimSpace(msg.Source)
	msg.EventID = strings.TrimSpace(msg.EventID)
	msg.Title = strings.TrimSpace(msg.Title)
	msg.Content = strings.TrimSpace(msg.Content)
	msg.Link = strings.TrimSpace(msg.Link)
	msg.LinkText = strings.TrimSpace(msg.LinkText)

	if msg.Source == "" {
		return Message{}, errors.New("source is required")
	}
	if len(msg.Source) > maxSourceLen {
		return Message{}, errors.New("source exceeds maximum length")
	}
	if msg.EventID == "" {
		return Message{}, errors.New("event_id is required")
	}
	if len(msg.EventID) > maxEventIDLen {
		return Message{}, errors.New("event_id exceeds maximum length")
	}
	priority, ok := ParsePriority(string(msg.Priority))
	if !ok {
		return Message{}, fmt.Errorf("invalid priority %q", msg.Priority)
	}
	msg.Priority = priority
	if msg.Title == "" {
		return Message{}, errors.New("title is required")
	}
	msg.Title = truncateRunes(msg.Title, maxTitleRunes)
	if msg.Content == "" {
		return Message{}, errors.New("content is required")
	}
	msg.Content = truncateRunes(msg.Content, maxContentLen)
	if err := ValidateInternalLink(msg.Link); err != nil {
		return Message{}, err
	}
	if msg.Link == "" {
		msg.LinkText = ""
	} else {
		msg.LinkText = truncateRunes(msg.LinkText, maxLinkTextLen)
	}
	return msg, nil
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func toMessageItem(row store.MessageJoinRow) MessageItem {
	return MessageItem{
		ID:        row.ID,
		Source:    row.Source,
		EventID:   row.EventID,
		Priority:  Priority(row.Priority),
		Title:     row.Title,
		Content:   row.Content,
		Link:      row.Link,
		LinkText:  row.LinkText,
		CreatedAt: row.CreatedAt,
		Read:      row.ReadAt != nil,
		ReadAt:    row.ReadAt,
	}
}
