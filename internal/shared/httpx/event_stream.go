// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package httpx

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// EventStream writes and flushes SSE frames with a deadline for slow clients.
func EventStream(c *gin.Context) (send func(string, any) bool, closeStream func()) {
	const writeTimeout = 5 * time.Second
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store, no-transform")
	c.Header("X-Accel-Buffering", "no")
	writer := http.NewResponseController(c.Writer)
	return func(event string, data any) bool {
		if c.Request.Context().Err() != nil {
			return false
		}
		if err := writer.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		errorsBefore := len(c.Errors)
		c.SSEvent(event, data)
		if len(c.Errors) != errorsBefore || writer.Flush() != nil {
			return false
		}
		// The deadline applies to one frame. Leaving it set closes idle HTTP/2 streams.
		err := writer.SetWriteDeadline(time.Time{})
		return err == nil || errors.Is(err, http.ErrNotSupported)
	}, func() { _ = writer.SetWriteDeadline(time.Time{}) }
}
