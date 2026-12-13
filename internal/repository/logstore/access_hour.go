// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type hourRows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

// Preserve a read/write error as well as any error releasing the cursor or batch.
func closeHourResource(c io.Closer, result *error) {
	if e := c.Close(); e != nil {
		*result = errors.Join(*result, e)
	}
}

type hourBackend interface {
	hourQuery(context.Context, string, ...any) (hourRows, error)
	hourSettings() string
	putCarry(context.Context, []hourPart) error
}

const hourFields = "request_count,error_count,bytes_sent,request_length,owned_request_count,owned_error_count,owned_bytes_sent,owned_request_length"

func (*gormLogStore) hourSettings() string       { return "" }
func (*clickhouseLogStore) hourSettings() string { return chExactReadSettings }
func (s *gormLogStore) hourQuery(ctx context.Context, q string, args ...any) (hourRows, error) {
	// If the freeze guard opened a transaction on this same application database, participate in it.
	if tx, ok := ctx.Value(hourTxKey{}).(*gorm.DB); ok {
		if e := sameHourPool(s.db, tx); e != nil {
			return nil, e
		}
		return tx.Raw(q, args...).Rows()
	}
	return s.db.WithContext(ctx).Raw(q, args...).Rows()
}
func (*clickhouseLogStore) hourQuery(ctx context.Context, q string, args ...any) (hourRows, error) {
	c, e := chConn()
	if e != nil {
		return nil, e
	}
	return c.Query(ctx, q, args...)
}

func sameHourPool(expected, actual *gorm.DB) error {
	a, e := expected.DB()
	if e != nil {
		return e
	}
	b, e := actual.DB()
	if e != nil {
		return e
	}
	if a != b {
		return errors.New("access-hour relational database changed")
	}
	return nil
}

type hourTxKey struct{}

func withHourMigration(ctx context.Context, f func(context.Context) error) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		if tx.Name() == dbNameSQLite {
			r := tx.Model(&model.SystemConfig{}).Where("key=? AND value=?", logMigrationKey, migratingValue).UpdateColumn("value", gorm.Expr("value"))
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return errors.New("access-hour import requires a frozen log store")
			}
		}
		var marker model.SystemConfig
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&marker, "key=?", logMigrationKey).Error; e != nil {
			return e
		}
		if marker.Value != migratingValue {
			return errors.New("access-hour import requires a frozen log store")
		}
		return f(context.WithValue(ctx, hourTxKey{}, tx))
	})
}
func retainedHour(now time.Time) int64 {
	return now.UTC().Truncate(time.Hour).Add(-90*24*time.Hour + time.Hour).Unix()
}
func hourSince(since time.Time) int64 {
	floor := retainedHour(time.Now())
	if since.IsZero() {
		return floor
	}
	s := since.Unix()
	if since.Nanosecond() != 0 {
		s++
	}
	return max(floor, s)
}
func hourTotals(ctx context.Context, b hourBackend, node string, since time.Time, perHost bool, visit func(string, int64, string, [4]int64) error) (err error) {
	h := "''"
	group := "hour_sec,node_id"
	order := group
	if perHost {
		h = "host"
		group += ",host"
		order = group
	}
	cols := "sum(request_count),sum(error_count),sum(bytes_sent),sum(request_length)"
	// Cross-source sums must fit the same signed counters on every engine; never saturate or wrap.
	if b.hourSettings() != "" {
		cols = "accurateCast(sum(toInt128(request_count)),'Int64'),accurateCast(sum(toInt128(error_count)),'Int64'),accurateCast(sum(toInt128(bytes_sent)),'Int64'),accurateCast(sum(toInt128(request_length)),'Int64')"
	}
	q := "SELECT node_id,hour_sec," + h + "," + cols + " FROM of_access_hour_contributions WHERE hour_sec>=?"
	args := []any{hourSince(since)}
	if node = strings.TrimSpace(node); node != "" {
		q += " AND node_id=?"
		args = append(args, node)
	}
	rs, e := b.hourQuery(ctx, q+" GROUP BY "+group+" ORDER BY "+order+b.hourSettings(), args...)
	if e != nil {
		return e
	}
	defer closeHourResource(rs, &err)
	for rs.Next() {
		var n, h string
		var sec int64
		var c [4]int64
		if e := rs.Scan(&n, &sec, &h, &c[0], &c[1], &c[2], &c[3]); e != nil {
			return e
		}
		if e := visit(n, sec, h, c); e != nil {
			return e
		}
	}
	return rs.Err()
}
func persistedAccessHours(ctx context.Context, b hourBackend, n string, since time.Time) ([]m.AccessLogHourly, error) {
	var out []m.AccessLogHourly
	e := hourTotals(ctx, b, n, since, true, func(n string, s int64, h string, c [4]int64) error {
		out = append(out, m.AccessLogHourly{NodeID: n, Hour: time.Unix(s, 0).UTC(), Host: h, RequestCount: c[0], ErrorCount: c[1], BytesSent: c[2], RequestLength: c[3]})
		return nil
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}
func persistedNodeTraffic(ctx context.Context, b hourBackend, n string, since time.Time) ([]m.NodeTrafficHourly, error) {
	var out []m.NodeTrafficHourly
	e := hourTotals(ctx, b, n, since, false, func(n string, s int64, _ string, c [4]int64) error {
		out = append(out, m.NodeTrafficHourly{NodeID: n, Hour: time.Unix(s, 0).UTC(), RequestCount: c[0], ErrorCount: c[1]})
		return nil
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

type hourKey struct {
	Sec        int64
	Node, Host string
}
type hourPart struct {
	hourKey
	Origin   string
	Counters [8]int64
}

func (v hourPart) values() []any {
	x := []any{v.Sec, v.Node, v.Host, v.Origin}
	for _, n := range v.Counters {
		x = append(x, n)
	}
	return x
}
func validCounters(c [4]int64) bool {
	return c[0] >= 0 && c[1] >= 0 && c[1] <= c[0] && c[2] >= 0 && c[3] >= 0 && (c[0] > 0 || c[2] == 0 && c[3] == 0)
}
func delta(v hourPart) (c [4]int64) {
	for i := range c {
		c[i] = v.Counters[i] - v.Counters[i+4]
	}
	return
}
func validOrigin(s string) bool {
	return len(s) == 32 && strings.Trim(s, "0123456789abcdef") == "" && strings.Trim(s, "0") != ""
}
func (v hourPart) valid() bool {
	var t, o [4]int64
	copy(t[:], v.Counters[:4])
	copy(o[:], v.Counters[4:])
	return validOrigin(v.Origin) && v.Sec >= 0 && v.Sec <= math.MaxUint32 && v.Sec%3600 == 0 && validCounters(t) && validCounters(o) && validCounters(delta(v))
}
func (s *gormLogStore) putCarry(ctx context.Context, vs []hourPart) error {
	if len(vs) == 0 {
		return nil
	}
	cols := strings.Split(hourFields, ",")
	set := make([]string, len(cols))
	for i, n := range cols {
		set[i] = n + "=excluded." + n
	}
	tx := db.DB(ctx)
	if e := sameHourPool(s.db, tx); e != nil {
		return e
	}
	// Each carry row binds four key fields and eight counters. Keep batches
	// below the default parameter limit of older SQLite databases.
	const carryBatchRows, carryBindingCount = 70, 12
	for len(vs) > 0 {
		n := min(carryBatchRows, len(vs))
		args := make([]any, 0, n*carryBindingCount)
		for _, p := range vs[:n] {
			args = append(args, p.values()...)
		}
		stmt := "INSERT INTO of_access_hour_carry(hour_sec,node_id,host,origin," + hourFields + ") VALUES " + strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?,?,?,?,?,?,?),", n), ",") + " ON CONFLICT(hour_sec,node_id,host,origin) DO UPDATE SET " + strings.Join(set, ",") + " WHERE of_access_hour_carry.request_count<excluded.request_count"
		if e := tx.Exec(stmt, args...).Error; e != nil {
			return e
		}
		vs = vs[n:]
	}
	return nil
}
func (s *clickhouseLogStore) putCarry(ctx context.Context, vs []hourPart) (err error) {
	if len(vs) == 0 {
		return nil
	}
	c, e := chConn()
	if e != nil {
		return e
	}
	batch, e := c.PrepareBatch(ctx, "INSERT INTO of_access_hour_carry(hour_sec,node_id,host,origin,"+hourFields+")")
	if e != nil {
		return e
	}
	defer closeHourResource(batch, &err)
	for _, p := range vs {
		a := p.values()
		for i, count := range p.Counters {
			if count < 0 {
				return errors.New("negative access-hour counter")
			}
			a[i+4] = uint64(count)
		}
		if e := batch.Append(a...); e != nil {
			return e
		}
	}
	return batch.Send()
}
func identifyHourStore(ctx context.Context, b hourBackend) (id string, err error) {
	r, e := b.hourQuery(ctx, "SELECT slot,origin FROM of_access_hour_store LIMIT 2"+b.hourSettings())
	if e != nil {
		return "", e
	}
	defer closeHourResource(r, &err)
	var slot uint8
	if !r.Next() {
		if e = r.Err(); e != nil {
			return "", e
		}
		return "", sql.ErrNoRows
	}
	if e = r.Scan(&slot, &id); e != nil {
		return "", e
	}
	if slot != 1 || !validOrigin(id) || r.Next() {
		return "", fmt.Errorf("invalid access-hour database identity")
	}
	return id, r.Err()
}

// CleanupAccessHours is called by the existing active-store daily cleanup. Native
// CH TTLs handle both tables; every query applies the same exact UTC hour cutoff.
func CleanupAccessHours(ctx context.Context, s *Store, now time.Time) (int64, error) {
	switch b := s.AccessLogs.(type) {
	case *clickhouseLogStore:
		return 0, nil
	case *gormLogStore:
		cut := retainedHour(now)
		var arg any = cut
		if isPostgresDialect(b.db) {
			arg = time.Unix(cut, 0).UTC()
		}
		var n int64
		err := b.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, v := range []struct {
				q   string
				arg any
			}{{"DELETE FROM of_access_hour_carry WHERE hour_sec<?", cut}, {"DELETE FROM of_access_log_hourly WHERE hour<?", arg}} {
				res := tx.Exec(v.q, v.arg)
				if res.Error != nil {
					return res.Error
				}
				n += res.RowsAffected
			}
			return nil
		})
		return n, err
	default:
		return 0, errors.New("storage has no access-hour retention")
	}
}

// Every batch increments the same total and locally owned counters.
var accessHourConflict = func() string {
	updates := strings.Split(hourFields, ",")
	for i, col := range updates {
		updates[i] = col + "=of_access_log_hourly." + col + "+excluded." + col
	}
	return " ON CONFLICT(node_id,hour,host) DO UPDATE SET " + strings.Join(updates, ",")
}()

// Aggregate once per batch inside the detail transaction. Stable lock order
// avoids deadlocks between PostgreSQL writers touching overlapping buckets.
func accumulateAccessHours(tx *gorm.DB, rows []m.NodeAccessLog, now time.Time) error {
	floor := retainedHour(now)
	const bindings = 11
	totals := make(map[hourKey][4]int64)
	for i := range rows {
		row := &rows[i]
		k := hourKey{row.LoggedAt.UTC().Truncate(time.Hour).Unix(), row.NodeID, row.Host}
		if k.Sec < floor {
			continue
		}
		c := totals[k]
		if row.BytesSent > math.MaxInt64 || row.RequestLength > math.MaxInt64 || c[2] > math.MaxInt64-int64(row.BytesSent) || c[3] > math.MaxInt64-int64(row.RequestLength) {
			return errors.New("access-hour byte count exceeds signed range")
		}
		c[0]++
		if row.StatusCode >= http.StatusInternalServerError {
			c[1]++
		}
		c[2] += int64(row.BytesSent)
		c[3] += int64(row.RequestLength)
		totals[k] = c
	}
	if len(totals) == 0 {
		return nil
	}
	keys := slices.AppendSeq(make([]hourKey, 0, len(totals)), maps.Keys(totals))
	slices.SortFunc(keys, cmpKey)
	postgres := isPostgresDialect(tx)
	for chunk := range slices.Chunk(keys, portableBindLimit/bindings) {
		args := make([]any, 0, len(chunk)*bindings)
		for _, k := range chunk {
			var hour any
			if postgres {
				hour = time.Unix(k.Sec, 0).UTC()
			} else {
				hour = k.Sec
			}
			args = append(args, k.Node, hour, k.Host)
			c := totals[k]
			for range 2 {
				for _, v := range c {
					args = append(args, v)
				}
			}
		}
		q := "INSERT INTO of_access_log_hourly(node_id,hour,host," + hourFields + ") VALUES " + strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?,?,?,?,?,?),", len(chunk)), ",") + accessHourConflict
		if err := tx.Exec(q, args...).Error; err != nil {
			return err
		}
	}
	return nil
}
