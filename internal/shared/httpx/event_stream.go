// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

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
		c.SSEvent(event, data)
		return writer.Flush() == nil
	}, func() { _ = writer.SetWriteDeadline(time.Time{}) }
}
