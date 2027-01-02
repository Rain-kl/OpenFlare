// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package inbox provides admin HTTP handlers for reading and managing internal inbox messages.
package inbox

import (
	"context"

	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
)

// Summary re-exports the controlplane inbox summary projection for API docs.
type Summary = cpinbox.Summary

// MessageItem re-exports the controlplane inbox message projection for API docs.
type MessageItem = cpinbox.MessageItem

// ListResult re-exports the controlplane inbox list response for API docs.
type ListResult = cpinbox.ListResult

// ListMessagesQuery binds filter and pagination query parameters for inbox listings.
type ListMessagesQuery struct {
	Unread   bool   `form:"unread"`
	Priority string `form:"priority"`
	Source   string `form:"source"`
	Page     int    `form:"page"`
	PageSize int    `form:"page_size"`
}

// SetReadStateRequest binds the desired read flag for a single message.
type SetReadStateRequest struct {
	Read *bool `json:"read" binding:"required"`
}

// MarkReadAllRequest binds the scope and upper-bound message ID for a batch mark-as-read action.
type MarkReadAllRequest struct {
	Priority     string `json:"priority"`
	Source       string `json:"source"`
	MaxMessageID uint64 `json:"max_message_id"`
}

// MarkReadAllResponse reports how many unread messages were updated.
type MarkReadAllResponse struct {
	Updated int64 `json:"updated"`
}

func getSummary(ctx context.Context, userID uint64) (cpinbox.Summary, error) {
	return cpinbox.GetSummary(ctx, userID)
}

func listMessages(ctx context.Context, userID uint64, q ListMessagesQuery) (cpinbox.ListResult, error) {
	return cpinbox.ListMessages(ctx, userID, cpinbox.ListFilter{
		UnreadOnly: q.Unread,
		Priority:   cpinbox.Priority(q.Priority),
		Source:     q.Source,
		Page:       q.Page,
		PageSize:   q.PageSize,
	})
}

func getMessage(ctx context.Context, userID, messageID uint64) (cpinbox.MessageItem, error) {
	return cpinbox.GetMessage(ctx, userID, messageID)
}

func setReadState(ctx context.Context, userID, messageID uint64, read bool) (cpinbox.MessageItem, error) {
	return cpinbox.SetReadState(ctx, userID, messageID, read)
}

func markReadAll(ctx context.Context, userID uint64, req MarkReadAllRequest) (MarkReadAllResponse, error) {
	updated, err := cpinbox.MarkReadBatch(ctx, userID, cpinbox.BatchReadRequest{
		Priority:     cpinbox.Priority(req.Priority),
		Source:       req.Source,
		MaxMessageID: req.MaxMessageID,
	})
	if err != nil {
		return MarkReadAllResponse{}, err
	}
	return MarkReadAllResponse{Updated: updated}, nil
}
