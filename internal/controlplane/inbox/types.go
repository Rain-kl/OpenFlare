// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package inbox owns internal admin messages, per-recipient read state, and deduplicated publishing.
package inbox

import (
	"errors"
	"strings"
	"time"
)

// Priority ranks the urgency of an inbox message from P0 (most urgent) to P3 (informational).
type Priority string

const (
	// P0 marks global service outages or critical emergencies.
	P0 Priority = "P0"
	// P1 marks serious single-node or core service failures.
	P1 Priority = "P1"
	// P2 marks warnings and ordinary permanent task failures.
	P2 Priority = "P2"
	// P3 marks informational notices and recovery events.
	P3 Priority = "P3"

	maxSourceLen   = 64
	maxEventIDLen  = 191
	maxTitleRunes  = 255
	maxContentLen  = 8192
	maxLinkLen     = 512
	maxLinkTextLen = 128

	defaultPage          = 1
	defaultPageSize      = 20
	maxPageSize          = 100
	defaultCleanupBatch  = 500
)

var (
	// ErrInvalidMessage indicates a published message failed validation.
	ErrInvalidMessage = errors.New("invalid inbox message")
	// ErrMessageNotFound indicates the message does not exist or is not visible to the user.
	ErrMessageNotFound = errors.New("inbox message not found")
	// ErrInvalidFilter indicates an invalid query or batch-read filter.
	ErrInvalidFilter = errors.New("invalid inbox filter")
)

var priorityRanks = map[Priority]int{
	P0: 0,
	P1: 1,
	P2: 2,
	P3: 3,
}

// ParsePriority normalizes and validates a priority string (P0-P3).
func ParsePriority(raw string) (Priority, bool) {
	p := Priority(strings.ToUpper(strings.TrimSpace(raw)))
	_, ok := priorityRanks[p]
	return p, ok
}

// PriorityRank returns the numeric rank of a priority (0 is highest urgency).
func PriorityRank(p Priority) (int, bool) {
	rank, ok := priorityRanks[p]
	return rank, ok
}

// PriorityMatchesMin reports whether msgPriority is at least as urgent as minPriority.
func PriorityMatchesMin(msgPriority, minPriority Priority) bool {
	msgRank, msgOK := priorityRanks[msgPriority]
	minRank, minOK := priorityRanks[minPriority]
	if !msgOK || !minOK {
		return false
	}
	return msgRank <= minRank
}

// ValidateInternalLink ensures link is either empty or a safe relative internal path.
func ValidateInternalLink(link string) error {
	if link == "" {
		return nil
	}
	if len(link) > maxLinkLen {
		return errors.New("link exceeds maximum length")
	}
	if !strings.HasPrefix(link, "/") || strings.HasPrefix(link, "//") {
		return errors.New("link must be a relative path starting with a single slash")
	}
	if strings.ContainsAny(link, "\\\r\n\t ") || strings.Contains(link, "://") {
		return errors.New("link contains forbidden characters or scheme")
	}
	return nil
}

// Message carries the universal fields required to publish an inbox message.
type Message struct {
	EventID  string
	Source   string
	Priority Priority
	Title    string
	Content  string
	Link     string
	LinkText string
}

// PublishResult reports the message ID and whether it was newly created.
type PublishResult struct {
	MessageID uint64
	Created   bool
}

// Summary holds a user's unread count and latest visible message ID.
type Summary struct {
	UnreadCount     int64  `json:"unread_count"`
	LatestMessageID uint64 `json:"latest_message_id"`
}

// MessageItem represents a single inbox message paired with the requesting user's read state.
type MessageItem struct {
	ID        uint64     `json:"id"`
	Source    string     `json:"source"`
	EventID   string     `json:"event_id"`
	Priority  Priority   `json:"priority"`
	Title     string     `json:"title"`
	Content   string     `json:"content"`
	Link      string     `json:"link"`
	LinkText  string     `json:"link_text"`
	CreatedAt time.Time  `json:"created_at"`
	Read      bool       `json:"read"`
	ReadAt    *time.Time `json:"read_at,omitempty"`
}

// ListFilter scopes inbox list queries for a single administrator.
type ListFilter struct {
	UnreadOnly bool
	Priority   Priority
	Source     string
	Page       int
	PageSize   int
}

// ListResult returns paginated inbox messages, the upper-bound message ID, and available sources.
type ListResult struct {
	Total        int64         `json:"total"`
	Results      []MessageItem `json:"results"`
	MaxMessageID uint64        `json:"max_message_id"`
	Sources      []string      `json:"sources"`
}

// BatchReadRequest describes a scoped mark-as-read operation bounded by MaxMessageID.
type BatchReadRequest struct {
	Priority     Priority
	Source       string
	MaxMessageID uint64
}
