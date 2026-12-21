// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import (
	"errors"
	"fmt"
	"iter"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Capacity source is persisted and copied with the hour. The legacy report is
// an observation of ClickHouse's min/max calculation, not an adjacent delta.
const (
	CapacityAdjacent = "adjacent-v1"
	CapacityLegacyCH = "ch-extrema-v1"
)

// CapacityHour is an absolute result, not an increment to add to a prior
// result. CPU and memory have independent denominators (a zero memory total
// means unknown, whereas 0 used of a known positive total is a real sample).
type CapacityHour struct {
	NodeID           string  `gorm:"column:node_id"`
	Hour             int64   `gorm:"column:hour"`
	SourceAlgorithm  string  `gorm:"column:source_algorithm"`
	Revision         int64   `gorm:"column:revision"` // Nonzero monotonic write fence; supplied by the bucket publisher.
	CPUUsageSum      float64 `gorm:"column:cpu_usage_sum"`
	CPUUsageCount    int64   `gorm:"column:cpu_usage_count"`
	MemoryUsageSum   float64 `gorm:"column:memory_usage_sum"`
	MemoryUsageCount int64   `gorm:"column:memory_usage_count"`
	NetworkRxBytes   int64   `gorm:"column:network_rx_bytes"`
	NetworkTxBytes   int64   `gorm:"column:network_tx_bytes"`
	DiskReadBytes    int64   `gorm:"column:disk_read_bytes"`
	DiskWriteBytes   int64   `gorm:"column:disk_write_bytes"`
	// CH historically retained four extrema as well as its per-part reported
	// ranges. Store both when importing; neither reconstructs a reset sequence.
	NetworkRxMin *int64 `gorm:"column:network_rx_min"`
	NetworkRxMax *int64 `gorm:"column:network_rx_max"`
	NetworkTxMin *int64 `gorm:"column:network_tx_min"`
	NetworkTxMax *int64 `gorm:"column:network_tx_max"`
	DiskReadMin  *int64 `gorm:"column:disk_read_min"`
	DiskReadMax  *int64 `gorm:"column:disk_read_max"`
	DiskWriteMin *int64 `gorm:"column:disk_write_min"`
	DiskWriteMax *int64 `gorm:"column:disk_write_max"`
}

// CapacityHourKey is the compound key used for portable keyset pagination.
type CapacityHourKey struct {
	NodeID string
	Hour   int64
}

// Key identifies a node and UTC hour.
func (f CapacityHour) Key() CapacityHourKey { return CapacityHourKey{NodeID: f.NodeID, Hour: f.Hour} }

// InsertColumns defines the portable write order.
func (CapacityHour) InsertColumns() string {
	return "node_id, hour, source_algorithm, revision, cpu_usage_sum, cpu_usage_count, memory_usage_sum, memory_usage_count, network_rx_bytes, network_tx_bytes, disk_read_bytes, disk_write_bytes, network_rx_min, network_rx_max, network_tx_min, network_tx_max, disk_read_min, disk_read_max, disk_write_min, disk_write_max"
}

// TableName maps the fact to its storage table.
func (CapacityHour) TableName() string { return "of_node_capacity_hours" }

// ReduceCapacityHour folds one node's complete UTC bucket, including the
// incoming edge from its most recent previous sample (even across idle hours).
// The cursor orders by time, ID, then the full capacity signature so identical
// retries are adjacent. ID zero identifies an observation by its full signature.
// A late sample requires rebuilding this bucket and the hour of its direct
// successor, not every intervening empty hour. On partial reads discard the
// entire result. An empty input yields nil, never a manufactured zero bucket.
func ReduceCapacityHour(node string, hour time.Time, predecessor *NodeMetricSnapshot, samples iter.Seq2[NodeMetricSnapshot, error]) (*CapacityHour, error) {
	hour = hour.UTC()
	if node == "" || !hour.Equal(hour.Truncate(time.Hour)) || hour.IsZero() {
		return nil, errors.New("capacity hour requires a node and UTC hour boundary")
	}
	if predecessor != nil && (predecessor.NodeID != node || !predecessor.CapturedAt.Before(hour) || predecessor.CapturedAt.IsZero()) {
		return nil, errors.New("capacity predecessor outside node or before-hour contract")
	}
	fact := CapacityHour{NodeID: node, Hour: hour.Unix(), SourceAlgorithm: CapacityAdjacent}
	// Distinct observations without an ID can share a clock tick. Keep each
	// gauge reading, but only one counter endpoint per tick: there is no
	// evidence of the order of resets within it.
	var last, endpoint, prior NodeMetricSnapshot
	if predecessor != nil {
		endpoint = *predecessor
	}
	finish := func() error {
		if prior.NodeID == "" {
			return nil
		}
		return fact.includeCounterEdge(prior, endpoint)
	}
	for s, err := range samples {
		if err != nil {
			return nil, err
		}
		if err := fact.validateSample(s, last, hour); err != nil {
			return nil, err
		}
		skip, err := advanceCapacitySample(s, &last, &prior, &endpoint, finish)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		fact.addGaugeSample(s)
	}
	if fact.CPUUsageCount == 0 {
		return nil, nil
	}
	if err := finish(); err != nil {
		return nil, err
	}
	if !isFinite(fact.CPUUsageSum) || !isFinite(fact.MemoryUsageSum) {
		return nil, errors.New("capacity percentage sum overflow")
	}
	return &fact, nil
}

func advanceCapacitySample(
	s NodeMetricSnapshot,
	last, prior, endpoint *NodeMetricSnapshot,
	finish func() error,
) (bool, error) {
	if s.CapturedAt.Equal(last.CapturedAt) && s.ID == last.ID {
		if sameCapacitySample(*last, s) {
			return true, nil
		}
		if s.ID != 0 {
			return false, fmt.Errorf("capacity sample %d has conflicting values", s.ID)
		}
		endpoint.MergeCapacityCounters(s)
	} else {
		if err := finish(); err != nil {
			return false, err
		}
		*prior, *endpoint = *endpoint, s
	}
	*last = s
	return false, nil
}

func (f *CapacityHour) addGaugeSample(s NodeMetricSnapshot) {
	f.CPUUsageSum += s.CPUUsagePercent
	f.CPUUsageCount++
	if s.MemoryTotalBytes > 0 {
		f.MemoryUsageSum += 100 * float64(s.MemoryUsedBytes) / float64(s.MemoryTotalBytes)
		f.MemoryUsageCount++
	}
}

// MergeCapacityCounters combines unordered, same-tick observations into
// the same endpoint for both the current hour and its successor.
func (s *NodeMetricSnapshot) MergeCapacityCounters(other NodeMetricSnapshot) {
	s.NetworkRxBytes = max(s.NetworkRxBytes, other.NetworkRxBytes)
	s.NetworkTxBytes = max(s.NetworkTxBytes, other.NetworkTxBytes)
	s.DiskReadBytes = max(s.DiskReadBytes, other.DiskReadBytes)
	s.DiskWriteBytes = max(s.DiskWriteBytes, other.DiskWriteBytes)
}

func (f *CapacityHour) includeCounterEdge(prev, s NodeMetricSnapshot) error {
	for _, field := range []struct {
		old, now int64
		sum      *int64
	}{
		{prev.NetworkRxBytes, s.NetworkRxBytes, &f.NetworkRxBytes},
		{prev.NetworkTxBytes, s.NetworkTxBytes, &f.NetworkTxBytes},
		{prev.DiskReadBytes, s.DiskReadBytes, &f.DiskReadBytes},
		{prev.DiskWriteBytes, s.DiskWriteBytes, &f.DiskWriteBytes},
	} {
		// A reset, unknown (negative) endpoint, or unchanged value contributes no bytes.
		if field.old < 0 || field.now <= field.old {
			continue
		}
		delta := field.now - field.old
		if *field.sum > math.MaxInt64-delta {
			return errors.New("capacity counter sum overflows int64")
		}
		*field.sum += delta
	}
	return nil
}

func isFinite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func sameCapacitySample(a, b NodeMetricSnapshot) bool {
	return a.CPUUsagePercent == b.CPUUsagePercent && a.MemoryUsedBytes == b.MemoryUsedBytes &&
		a.MemoryTotalBytes == b.MemoryTotalBytes && a.NetworkRxBytes == b.NetworkRxBytes &&
		a.NetworkTxBytes == b.NetworkTxBytes && a.DiskReadBytes == b.DiskReadBytes && a.DiskWriteBytes == b.DiskWriteBytes
}

// Validate rejects facts that would lose information on a different backend.
// Apply it during read-only preflight, before writing the first destination page.
func (f CapacityHour) Validate() error {
	if f.NodeID == "" || !utf8.ValidString(f.NodeID) || strings.ContainsRune(f.NodeID, 0) || f.Hour < 0 || f.Hour > 253402297200 || f.Hour%3600 != 0 || f.Revision <= 0 {
		return errors.New("invalid capacity key or publication revision")
	}
	if err := f.validateTotals(); err != nil {
		return err
	}
	if f.SourceAlgorithm != CapacityAdjacent && f.SourceAlgorithm != CapacityLegacyCH {
		return errors.New("unknown capacity algorithm")
	}
	for _, pair := range [][2]*int64{{f.NetworkRxMin, f.NetworkRxMax}, {f.NetworkTxMin, f.NetworkTxMax}, {f.DiskReadMin, f.DiskReadMax}, {f.DiskWriteMin, f.DiskWriteMax}} {
		if f.SourceAlgorithm == CapacityAdjacent {
			if pair[0] != nil || pair[1] != nil {
				return errors.New("adjacent capacity fact has historical extrema")
			}
		} else if pair[0] == nil || pair[1] == nil || *pair[0] > *pair[1] {
			return errors.New("invalid historical capacity extrema")
		}
	}
	return nil
}

func (f *CapacityHour) validateSample(s, prev NodeMetricSnapshot, hour time.Time) error {
	if s.NodeID != f.NodeID || (s.ID == 0 && !s.CapacityNaturalIdentity) || s.ID > math.MaxInt64 || s.CapturedAt.Before(hour) || !s.CapturedAt.Before(hour.Add(time.Hour)) {
		return errors.New("invalid capacity sample key or hour")
	}
	if !isFinite(s.CPUUsagePercent) {
		return errors.New("non-finite CPU value")
	}
	if s.CapturedAt.Before(prev.CapturedAt) || s.CapturedAt.Equal(prev.CapturedAt) && s.ID < prev.ID {
		return errors.New("capacity cursor out of order")
	}
	return nil
}

func (f CapacityHour) validateTotals() error {
	if !isFinite(f.CPUUsageSum) || f.CPUUsageCount <= 0 || !isFinite(f.MemoryUsageSum) || f.MemoryUsageCount < 0 || f.MemoryUsageCount > f.CPUUsageCount || (f.MemoryUsageCount == 0 && f.MemoryUsageSum != 0) || f.NetworkRxBytes < 0 || f.NetworkTxBytes < 0 || f.DiskReadBytes < 0 || f.DiskWriteBytes < 0 {
		return errors.New("unrepresentable capacity totals")
	}
	return nil
}
