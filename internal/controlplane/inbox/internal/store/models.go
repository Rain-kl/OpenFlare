// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package store owns persistence for inbox messages and per-user read states.
package store

import "time"

// MessageRow maps to the w_inbox_messages table.
type MessageRow struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement;column:id"`
	Source    string    `gorm:"size:64;not null;default:'';column:source;uniqueIndex:uk_inbox_messages_source_event"`
	EventID   string    `gorm:"size:191;not null;default:'';column:event_id;uniqueIndex:uk_inbox_messages_source_event"`
	Priority  string    `gorm:"size:8;not null;default:'P3';column:priority;index:idx_inbox_messages_priority_source"`
	Title     string    `gorm:"size:255;not null;default:'';column:title"`
	Content   string    `gorm:"type:text;not null;default:'';column:content"`
	Link      string    `gorm:"size:512;not null;default:'';column:link"`
	LinkText  string    `gorm:"size:128;not null;default:'';column:link_text"`
	CreatedAt time.Time `gorm:"not null;column:created_at;index:idx_inbox_messages_created_id"`
}

// TableName returns the backing table name for inbox messages.
func (MessageRow) TableName() string {
	return "w_inbox_messages"
}

// RecipientRow maps to the w_inbox_recipients table.
type RecipientRow struct {
	UserID    uint64     `gorm:"not null;column:user_id;uniqueIndex:uk_inbox_recipients_user_message"`
	MessageID uint64     `gorm:"not null;column:message_id;uniqueIndex:uk_inbox_recipients_user_message;index:idx_inbox_recipients_message_id"`
	ReadAt    *time.Time `gorm:"column:read_at"`
}

// TableName returns the backing table name for inbox recipients.
func (RecipientRow) TableName() string {
	return "w_inbox_recipients"
}

// MessageJoinRow holds a joined inbox message and recipient read timestamp.
type MessageJoinRow struct {
	ID        uint64     `gorm:"column:id"`
	Source    string     `gorm:"column:source"`
	EventID   string     `gorm:"column:event_id"`
	Priority  string     `gorm:"column:priority"`
	Title     string     `gorm:"column:title"`
	Content   string     `gorm:"column:content"`
	Link      string     `gorm:"column:link"`
	LinkText  string     `gorm:"column:link_text"`
	CreatedAt time.Time  `gorm:"column:created_at"`
	ReadAt    *time.Time `gorm:"column:read_at"`
}

// ListQuery carries normalized filters for querying inbox messages.
type ListQuery struct {
	UserID     uint64
	UnreadOnly bool
	Priority   string
	Source     string
	Page       int
	PageSize   int
}

// BatchReadQuery carries normalized filters for marking messages read.
type BatchReadQuery struct {
	UserID       uint64
	Priority     string
	Source       string
	MaxMessageID uint64
}
