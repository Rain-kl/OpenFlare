// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

var (
	// ErrDeliveryMissing means no request or child for the reservation was observed.
	ErrDeliveryMissing = errors.New("access delivery has no visible rows")
	// ErrDeliveryPartial means a strict subset of the reserved facts is visible.
	ErrDeliveryPartial = errors.New("access delivery is incomplete")
)

type chDeliveryDelta struct {
	requests map[uint64]m.NodeAccessLog
	events   map[string]m.RequestSecurityEvent
	observed int
}

func (delta chDeliveryDelta) complete() error {
	if delta.observed == 0 {
		return ErrDeliveryMissing
	}
	if len(delta.requests) > 0 || len(delta.events) > 0 {
		return ErrDeliveryPartial
	}
	return nil
}

// Only a pre-existing reservation with matching raw IDs reaches this path.
// A missing row is NOT authority to replay: the timed-out insert can still
// be running. Normal consumers may only confirm a complete, exact readback.
func inspectCHDelivery(ctx context.Context, batch []m.NodeAccessLog) (chDeliveryDelta, error) {
	delta := chDeliveryDelta{requests: make(map[uint64]m.NodeAccessLog, len(batch)), events: make(map[string]m.RequestSecurityEvent)}
	ids := make([]uint64, 0, len(batch))
	for _, r := range batch {
		if _, exists := delta.requests[r.ID]; exists || r.ID == 0 {
			return delta, ErrDeliveryConflict
		}
		ids = append(ids, r.ID)
		delta.requests[r.ID] = r
	}
	events, err := bindRequestEvents(batch)
	if err != nil {
		return delta, err
	}
	eventIDs := make([]string, 0, len(events))
	for _, e := range events {
		if _, exists := delta.events[e.EventID]; exists || e.EventID == "" {
			return delta, ErrDeliveryConflict
		}
		eventIDs = append(eventIDs, e.EventID)
		delta.events[e.EventID] = e
	}
	if err := delta.readRequests(ctx, ids); err != nil {
		return delta, err
	}
	if err := delta.readEvents(ctx, ids, eventIDs); err != nil {
		return delta, err
	}
	return delta, checkCHDeliveryHours(ctx, batch)
}

func (delta *chDeliveryDelta) readRequests(ctx context.Context, ids []uint64) error {
	c, err := chConn()
	if err != nil {
		return err
	}
	// Imported rows are not new contributions. Return a sentinel for them
	// rather than filtering a conflicting identity out of the result.
	fields := "if(rollup_input=1,id,toUInt64(0))," + strings.TrimPrefix(m.NodeAccessLog{}.InsertColumns(), "id,")
	rs, err := c.Query(ctx, "SELECT "+fields+" FROM of_node_access_logs WHERE id IN (?) LIMIT ?"+chExactReadSettings, ids, len(ids)+1)
	if err != nil {
		return err
	}
	defer func() { _ = rs.Close() }()
	rows, err := scanNodeAccessLogRows(rs)
	if err != nil {
		return err
	}
	for _, row := range rows {
		expected, ok := delta.requests[row.ID]
		if !ok || !sameCHRequest(expected, row) {
			return ErrDeliveryConflict
		}
		delete(delta.requests, row.ID)
		delta.observed++
	}
	return nil
}

func sameCHRequest(expected, actual m.NodeAccessLog) bool {
	expected.SecurityEvents = nil
	expected.RemoteAddr = strings.TrimSpace(expected.RemoteAddr)
	expected.UserAgent = strings.TrimSpace(expected.UserAgent)
	expected.CacheStatus = strings.TrimSpace(expected.CacheStatus)
	expected.LoggedAt = logTimestamp(expected.LoggedAt)
	// The native writer assigns created_at at insertion when absent.
	if expected.CreatedAt.IsZero() {
		expected.CreatedAt = actual.CreatedAt
	}
	expected.CreatedAt = logTimestamp(expected.CreatedAt)
	return reflect.DeepEqual(expected, actual)
}

func (delta *chDeliveryDelta) readEvents(ctx context.Context, ids []uint64, eventIDs []string) error {
	events, err := readCHRequestEvents(ctx, ids, eventIDs, len(eventIDs)+1)
	if err != nil {
		return err
	}
	for _, e := range events {
		expected, ok := delta.events[e.EventID]
		e.LoggedAt = e.LoggedAt.UTC()
		if !ok || !reflect.DeepEqual(expected, e) {
			return ErrDeliveryConflict
		}
		delete(delta.events, e.EventID)
		delta.observed++
	}
	return nil
}

// The parent INSERT may succeed while the materialized view fails. Compare
// all four locally-owned counters to the raw inputs for the affected UTC
// hours. Never use carry-over counters or assume count(*) alone is proof.
const chDeliveryHourMismatch = `SELECT count(*) FROM (
    SELECT bucket,host FROM (
        SELECT toInt64(toUnixTimestamp(toStartOfHour(logged_at))) bucket, host,
            toInt256(count()) r, toInt256(countIf(status_code>=500)) e,
            sum(toInt256(bytes_sent)) b,sum(toInt256(request_length)) l
        FROM of_node_access_logs
        WHERE node_id=? AND rollup_input=1 AND bucket IN (?) AND host IN (?)
        GROUP BY bucket,host
        UNION ALL
        SELECT toInt64(toUnixTimestamp(hour)) bucket, host, -toInt256(owned_request_count),
            -toInt256(owned_error_count),-toInt256(owned_bytes_sent),-toInt256(owned_request_length)
        FROM of_access_log_hourly
        WHERE node_id=? AND bucket IN (?) AND host IN (?)
    ) GROUP BY bucket,host HAVING sum(r)!=0 OR sum(e)!=0 OR sum(b)!=0 OR sum(l)!=0
    LIMIT 1
)`

func checkCHDeliveryHours(ctx context.Context, batch []m.NodeAccessLog) error {
	conn, err := chConn()
	if err != nil {
		return err
	}
	node := batch[0].NodeID
	hours := make([]int64, len(batch))
	hosts := make([]string, len(batch))
	for i, r := range batch {
		hours[i] = r.LoggedAt.UTC().Truncate(time.Hour).Unix()
		hosts[i] = r.Host
	}
	var mismatch uint64
	if err := conn.QueryRow(ctx, chDeliveryHourMismatch+chExactReadSettings, node, hours, hosts, node, hours, hosts).Scan(&mismatch); err != nil {
		return err
	}
	if mismatch != 0 {
		return ErrDeliveryConflict
	}
	return nil
}
