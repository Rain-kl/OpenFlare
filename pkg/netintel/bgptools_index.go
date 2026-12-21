// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"net/netip"
	"path/filepath"
	"sort"
)

const (
	bgpToolsIndexFilename = "bgptools-index.bin"
	bgpIdxMagic           = "OFBGPIDX"
	bgpIdxMagicLen        = 8
	bgpIdxFormatVersion   = uint32(1)
	bgpIdxFingerprintLen  = 32

	bgpIdxHeaderFixedBytes = 80
	bgpIdxSectionCount     = 12
	bgpIdxSectionDescBytes = 16
	bgpIdxHeaderSize       = bgpIdxHeaderFixedBytes + bgpIdxSectionCount*bgpIdxSectionDescBytes

	hdrOffMagic            = 0
	hdrOffVersion          = 8
	hdrOffFingerprint      = 16
	hdrOffASNsRecordCount  = 48
	hdrOffTagsRecordCount  = 52
	hdrOffTableRecordCount = 56
	hdrOffV4Count          = 60
	hdrOffV6Count          = 64
	hdrOffASNCount         = 68
	hdrOffTagBindCount     = 72
	hdrOffSections         = 80

	secV4Bounds    = 0
	secV4Slash24   = 1
	secV4Rows      = 2
	secV6Bounds    = 3
	secV6Rows      = 4
	secASNOrder    = 5
	secASNTable    = 6
	secTagIDs      = 7
	secClassDict   = 8
	secCountryDict = 9
	secTagDict     = 10
	secStringPool  = 11

	v4BoundsCount   = ipv4BitLen + 2
	v4Slash24Count  = (1 << 16) + 1
	v6BoundsCount   = ipv6BitLen + 2
	uint16ByteSize  = 2
	uint32ByteSize  = 4
	uint64ByteSize  = 8
	v4RowByteSize   = 12
	v6RowByteSize   = 24
	asnRowByteSize  = 36
	dictEntrySize   = 8
	ipv4Slash24Bits = 24
	ipv4HighShift   = 16
	ipv6HalfBits    = 64

	v4RowOffASN  = 4
	v4RowOffHits = 8

	v6RowOffLo   = 8
	v6RowOffASN  = 16
	v6RowOffHits = 20

	dictEntryOffLen = 4

	asnOffASN         = 0
	asnOffNameOff     = 4
	asnOffNameLen     = 8
	asnOffClassID     = 10
	asnOffCountryID   = 12
	asnOffFlags       = 14
	asnOffTagStart    = 16
	asnOffTagCount    = 20
	asnOffPrefixStart = 24
	asnOffPrefixCount = 28
	asnOffIPv4Count   = 32

	asnFlagHasMeta = uint16(1)
)

var errInvalidBGPIndex = errors.New("invalid bgp tools binary index")

type bgpIdxSection struct {
	off  int
	size int
}

type bgpToolsIndex struct {
	mmap             *mmapHandle
	data             []byte
	asnsRecordCount  int
	tagsRecordCount  int
	tableRecordCount int
	v4Count          uint32
	v6Count          uint32
	asnCount         uint32
	tagBindCount     uint32
	orderCount       uint32
	sections         [bgpIdxSectionCount]bgpIdxSection
	v6NonEmptyBits   []int
	classDict        []string
	countryDict      []string
	tagDict          []string
}

func openBGPToolsIndexFile(dir string, expectedFP [bgpIdxFingerprintLen]byte) (*bgpToolsIndex, error) {
	if dir == "" {
		return nil, errInvalidBGPIndex
	}
	indexPath := filepath.Join(dir, bgpToolsIndexFilename)
	data, unmap, err := mmapReadOnlyFile(indexPath)
	if err != nil {
		return nil, err
	}
	handle := newMmapHandle(data, unmap)
	idx, err := openBGPToolsIndexFromHandle(handle, expectedFP)
	if err != nil {
		handle.release()
		return nil, err
	}
	return idx, nil
}

func openBGPToolsIndexFromHandle(handle *mmapHandle, expectedFP [bgpIdxFingerprintLen]byte) (*bgpToolsIndex, error) {
	if handle == nil || len(handle.data) < bgpIdxHeaderSize {
		return nil, errInvalidBGPIndex
	}
	data := handle.data
	if string(data[hdrOffMagic:hdrOffMagic+bgpIdxMagicLen]) != bgpIdxMagic {
		return nil, errInvalidBGPIndex
	}
	if binary.LittleEndian.Uint32(data[hdrOffVersion:hdrOffVersion+uint32ByteSize]) != bgpIdxFormatVersion {
		return nil, errInvalidBGPIndex
	}
	if !bytes.Equal(data[hdrOffFingerprint:hdrOffFingerprint+bgpIdxFingerprintLen], expectedFP[:]) {
		return nil, errInvalidBGPIndex
	}

	idx := &bgpToolsIndex{
		mmap:             handle,
		data:             data,
		asnsRecordCount:  int(binary.LittleEndian.Uint32(data[hdrOffASNsRecordCount : hdrOffASNsRecordCount+uint32ByteSize])),
		tagsRecordCount:  int(binary.LittleEndian.Uint32(data[hdrOffTagsRecordCount : hdrOffTagsRecordCount+uint32ByteSize])),
		tableRecordCount: int(binary.LittleEndian.Uint32(data[hdrOffTableRecordCount : hdrOffTableRecordCount+uint32ByteSize])),
		v4Count:          binary.LittleEndian.Uint32(data[hdrOffV4Count : hdrOffV4Count+uint32ByteSize]),
		v6Count:          binary.LittleEndian.Uint32(data[hdrOffV6Count : hdrOffV6Count+uint32ByteSize]),
		asnCount:         binary.LittleEndian.Uint32(data[hdrOffASNCount : hdrOffASNCount+uint32ByteSize]),
		tagBindCount:     binary.LittleEndian.Uint32(data[hdrOffTagBindCount : hdrOffTagBindCount+uint32ByteSize]),
	}
	totalOrder := uint64(idx.v4Count) + uint64(idx.v6Count)
	if totalOrder > math.MaxUint32 {
		return nil, errInvalidBGPIndex
	}
	idx.orderCount = uint32(totalOrder)

	if err := idx.parseAndValidateSections(); err != nil {
		return nil, err
	}
	if err := idx.validateBoundsAndDicts(); err != nil {
		return nil, err
	}
	if err := idx.validateASNRows(); err != nil {
		return nil, err
	}
	idx.populateV6NonEmptyBits()
	return idx, nil
}

func (idx *bgpToolsIndex) parseAndValidateSections() error {
	dataLen := uint64(len(idx.data))
	for i := range bgpIdxSectionCount {
		descOff := hdrOffSections + i*bgpIdxSectionDescBytes
		secOff := binary.LittleEndian.Uint64(idx.data[descOff : descOff+uint64ByteSize])
		secSize := binary.LittleEndian.Uint64(idx.data[descOff+uint64ByteSize : descOff+bgpIdxSectionDescBytes])
		if secOff < bgpIdxHeaderSize || secOff > dataLen || secSize > dataLen-secOff {
			return errInvalidBGPIndex
		}
		if secOff > uint64(math.MaxInt) || secSize > uint64(math.MaxInt) {
			return errInvalidBGPIndex
		}
		idx.sections[i] = bgpIdxSection{
			off:  int(secOff),
			size: int(secSize),
		}
	}

	expectedExact := []struct {
		sec  int
		want uint64
	}{
		{secV4Bounds, uint64(v4BoundsCount) * uint64(uint32ByteSize)},
		{secV4Slash24, uint64(v4Slash24Count) * uint64(uint32ByteSize)},
		{secV4Rows, uint64(idx.v4Count) * uint64(v4RowByteSize)},
		{secV6Bounds, uint64(v6BoundsCount) * uint64(uint32ByteSize)},
		{secV6Rows, uint64(idx.v6Count) * uint64(v6RowByteSize)},
		{secASNOrder, uint64(idx.orderCount) * uint64(uint32ByteSize)},
		{secASNTable, uint64(idx.asnCount) * uint64(asnRowByteSize)},
		{secTagIDs, uint64(idx.tagBindCount) * uint64(uint16ByteSize)},
	}
	for _, spec := range expectedExact {
		if uint64(len(idx.sectionBytes(spec.sec))) != spec.want {
			return errInvalidBGPIndex
		}
	}
	for _, dictSec := range []int{secClassDict, secCountryDict, secTagDict} {
		if idx.sections[dictSec].size%dictEntrySize != 0 {
			return errInvalidBGPIndex
		}
	}
	return nil
}

func (idx *bgpToolsIndex) validateBoundsAndDicts() error {
	if !isMonotonicUint32Section(idx.sectionBytes(secV4Bounds), v4BoundsCount, 0, idx.v4Count) {
		return errInvalidBGPIndex
	}
	s24Start := idx.v4Bound(ipv4Slash24Bits)
	s24End := idx.v4Bound(ipv4Slash24Bits + 1)
	if !isMonotonicUint32Section(idx.sectionBytes(secV4Slash24), v4Slash24Count, s24Start, s24End) {
		return errInvalidBGPIndex
	}
	if !isMonotonicUint32Section(idx.sectionBytes(secV6Bounds), v6BoundsCount, 0, idx.v6Count) {
		return errInvalidBGPIndex
	}

	pool := idx.sectionBytes(secStringPool)
	var err error
	if idx.classDict, err = decodeDictSection(idx.sectionBytes(secClassDict), pool); err != nil {
		return err
	}
	if idx.countryDict, err = decodeDictSection(idx.sectionBytes(secCountryDict), pool); err != nil {
		return err
	}
	if idx.tagDict, err = decodeDictSection(idx.sectionBytes(secTagDict), pool); err != nil {
		return err
	}
	return nil
}

func isMonotonicUint32Section(raw []byte, count int, firstWant, lastWant uint32) bool {
	if len(raw) != count*uint32ByteSize || count < 2 {
		return false
	}
	first := binary.LittleEndian.Uint32(raw[:uint32ByteSize])
	if first != firstWant {
		return false
	}
	prev := first
	for i := 1; i < count; i++ {
		off := i * uint32ByteSize
		cur := binary.LittleEndian.Uint32(raw[off : off+uint32ByteSize])
		if cur < prev {
			return false
		}
		prev = cur
	}
	return prev == lastWant
}

func decodeDictSection(dictRaw, pool []byte) ([]string, error) {
	count := len(dictRaw) / dictEntrySize
	if count == 0 {
		return nil, nil
	}
	out := make([]string, count)
	poolLen := uint64(len(pool))
	for i := range count {
		base := i * dictEntrySize
		strOff := uint64(binary.LittleEndian.Uint32(dictRaw[base : base+uint32ByteSize]))
		strLen := uint64(binary.LittleEndian.Uint16(dictRaw[base+dictEntryOffLen : base+dictEntryOffLen+uint16ByteSize]))
		if strOff > poolLen || strLen > poolLen-strOff {
			return nil, errInvalidBGPIndex
		}
		out[i] = string(pool[strOff : strOff+strLen])
	}
	return out, nil
}

func (idx *bgpToolsIndex) validateASNRows() error {
	poolLen := uint64(len(idx.sectionBytes(secStringPool)))
	tbl := idx.sectionBytes(secASNTable)
	tagIDs := idx.sectionBytes(secTagIDs)
	var prevASN uint32

	for i := range idx.asnCount {
		row := tbl[int(i)*asnRowByteSize : (int(i)+1)*asnRowByteSize]
		asn := binary.LittleEndian.Uint32(row[asnOffASN : asnOffASN+uint32ByteSize])
		if asn == 0 || (i > 0 && asn <= prevASN) {
			return errInvalidBGPIndex
		}
		prevASN = asn

		nameOff := uint64(binary.LittleEndian.Uint32(row[asnOffNameOff : asnOffNameOff+uint32ByteSize]))
		nameLen := uint64(binary.LittleEndian.Uint16(row[asnOffNameLen : asnOffNameLen+uint16ByteSize]))
		if nameOff > poolLen || nameLen > poolLen-nameOff {
			return errInvalidBGPIndex
		}
		classID := int(binary.LittleEndian.Uint16(row[asnOffClassID : asnOffClassID+uint16ByteSize]))
		countryID := int(binary.LittleEndian.Uint16(row[asnOffCountryID : asnOffCountryID+uint16ByteSize]))
		if classID > len(idx.classDict) || countryID > len(idx.countryDict) {
			return errInvalidBGPIndex
		}

		tagStart := uint64(binary.LittleEndian.Uint32(row[asnOffTagStart : asnOffTagStart+uint32ByteSize]))
		tagCount := uint64(binary.LittleEndian.Uint16(row[asnOffTagCount : asnOffTagCount+uint16ByteSize]))
		if tagStart > uint64(idx.tagBindCount) || tagCount > uint64(idx.tagBindCount)-tagStart {
			return errInvalidBGPIndex
		}
		for j := range tagCount {
			off := int(tagStart+j) * uint16ByteSize //nolint:gosec // tagStart+j < idx.tagBindCount (uint32) and bounded by validated secTagIDs size
			tid := int(binary.LittleEndian.Uint16(tagIDs[off : off+uint16ByteSize]))
			if tid >= len(idx.tagDict) {
				return errInvalidBGPIndex
			}
		}

		pfxStart := uint64(binary.LittleEndian.Uint32(row[asnOffPrefixStart : asnOffPrefixStart+uint32ByteSize]))
		pfxCount := uint64(binary.LittleEndian.Uint32(row[asnOffPrefixCount : asnOffPrefixCount+uint32ByteSize]))
		ipv4Cnt := uint64(binary.LittleEndian.Uint32(row[asnOffIPv4Count : asnOffIPv4Count+uint32ByteSize]))
		if pfxStart > uint64(idx.orderCount) || pfxCount > uint64(idx.orderCount)-pfxStart || ipv4Cnt > pfxCount {
			return errInvalidBGPIndex
		}
	}
	return nil
}

func (idx *bgpToolsIndex) populateV6NonEmptyBits() {
	for bits := ipv6BitLen; bits >= 0; bits-- {
		if idx.v6Bound(bits) < idx.v6Bound(bits+1) {
			idx.v6NonEmptyBits = append(idx.v6NonEmptyBits, bits)
		}
	}
}

func (idx *bgpToolsIndex) retain() *bgpToolsIndex {
	if idx == nil {
		return nil
	}
	idx.mmap.retain()
	return idx
}

func (idx *bgpToolsIndex) release() {
	if idx == nil {
		return
	}
	idx.mmap.release()
}

func (idx *bgpToolsIndex) hasData() bool {
	return idx != nil && len(idx.data) > 0 && (idx.asnCount > 0 || idx.v4Count > 0 || idx.v6Count > 0)
}

func (idx *bgpToolsIndex) sectionBytes(sec int) []byte {
	s := idx.sections[sec]
	if s.size == 0 {
		return nil
	}
	return idx.data[s.off : s.off+s.size]
}

func (idx *bgpToolsIndex) v4Bound(bits int) uint32 {
	raw := idx.sectionBytes(secV4Bounds)
	off := bits * uint32ByteSize
	return binary.LittleEndian.Uint32(raw[off : off+uint32ByteSize])
}

func (idx *bgpToolsIndex) v4Slash24Offset(hi16 int) uint32 {
	raw := idx.sectionBytes(secV4Slash24)
	off := hi16 * uint32ByteSize
	return binary.LittleEndian.Uint32(raw[off : off+uint32ByteSize])
}

func (idx *bgpToolsIndex) v6Bound(bits int) uint32 {
	raw := idx.sectionBytes(secV6Bounds)
	off := bits * uint32ByteSize
	return binary.LittleEndian.Uint32(raw[off : off+uint32ByteSize])
}

func (idx *bgpToolsIndex) v4RowAddr(rowIdx uint32) uint32 {
	raw := idx.sectionBytes(secV4Rows)
	off := int(rowIdx) * v4RowByteSize
	return binary.LittleEndian.Uint32(raw[off : off+uint32ByteSize])
}

func (idx *bgpToolsIndex) v4RowPayload(rowIdx uint32) (asn uint32, hits int) {
	raw := idx.sectionBytes(secV4Rows)
	off := int(rowIdx) * v4RowByteSize
	asn = binary.LittleEndian.Uint32(raw[off+v4RowOffASN : off+v4RowOffASN+uint32ByteSize])
	hits = int(int32(binary.LittleEndian.Uint32(raw[off+v4RowOffHits : off+v4RowOffHits+uint32ByteSize]))) //nolint:gosec // stored as int32 bit pattern
	return asn, hits
}

func (idx *bgpToolsIndex) v6RowAddr(rowIdx uint32) (hi, lo uint64) {
	raw := idx.sectionBytes(secV6Rows)
	off := int(rowIdx) * v6RowByteSize
	hi = binary.LittleEndian.Uint64(raw[off : off+uint64ByteSize])
	lo = binary.LittleEndian.Uint64(raw[off+v6RowOffLo : off+v6RowOffLo+uint64ByteSize])
	return hi, lo
}

func (idx *bgpToolsIndex) v6RowPayload(rowIdx uint32) (asn uint32, hits int) {
	raw := idx.sectionBytes(secV6Rows)
	off := int(rowIdx) * v6RowByteSize
	asn = binary.LittleEndian.Uint32(raw[off+v6RowOffASN : off+v6RowOffASN+uint32ByteSize])
	hits = int(int32(binary.LittleEndian.Uint32(raw[off+v6RowOffHits : off+v6RowOffHits+uint32ByteSize]))) //nolint:gosec // stored as int32 bit pattern
	return asn, hits
}

func (idx *bgpToolsIndex) searchASNRow(asn uint32) ([]byte, bool) {
	if idx == nil || asn == 0 || idx.asnCount == 0 {
		return nil, false
	}
	tbl := idx.sectionBytes(secASNTable)
	pos := sort.Search(int(idx.asnCount), func(i int) bool {
		off := i * asnRowByteSize
		return binary.LittleEndian.Uint32(tbl[off+asnOffASN:off+asnOffASN+uint32ByteSize]) >= asn
	})
	if pos >= int(idx.asnCount) {
		return nil, false
	}
	row := tbl[pos*asnRowByteSize : (pos+1)*asnRowByteSize]
	if binary.LittleEndian.Uint32(row[asnOffASN:asnOffASN+uint32ByteSize]) != asn {
		return nil, false
	}
	return row, true
}

func (idx *bgpToolsIndex) lookupASNMeta(asn uint32) (asnMeta, bool) {
	row, ok := idx.searchASNRow(asn)
	if !ok {
		return asnMeta{}, false
	}
	flags := binary.LittleEndian.Uint16(row[asnOffFlags : asnOffFlags+uint16ByteSize])
	if flags&asnFlagHasMeta == 0 {
		return asnMeta{}, false
	}
	nameOff := int(binary.LittleEndian.Uint32(row[asnOffNameOff : asnOffNameOff+uint32ByteSize]))
	nameLen := int(binary.LittleEndian.Uint16(row[asnOffNameLen : asnOffNameLen+uint16ByteSize]))
	classID := int(binary.LittleEndian.Uint16(row[asnOffClassID : asnOffClassID+uint16ByteSize]))
	countryID := int(binary.LittleEndian.Uint16(row[asnOffCountryID : asnOffCountryID+uint16ByteSize]))

	var name, class, country string
	if nameLen > 0 {
		pool := idx.sectionBytes(secStringPool)
		name = string(pool[nameOff : nameOff+nameLen])
	}
	if classID > 0 && classID <= len(idx.classDict) {
		class = idx.classDict[classID-1]
	}
	if countryID > 0 && countryID <= len(idx.countryDict) {
		country = idx.countryDict[countryID-1]
	}
	return asnMeta{
		ASN:     asn,
		Name:    name,
		Class:   class,
		Country: country,
	}, true
}

func (idx *bgpToolsIndex) lookupASNTags(asn uint32) []string {
	row, ok := idx.searchASNRow(asn)
	if !ok {
		return nil
	}
	tagCount := int(binary.LittleEndian.Uint16(row[asnOffTagCount : asnOffTagCount+uint16ByteSize]))
	if tagCount == 0 {
		return nil
	}
	tagStart := int(binary.LittleEndian.Uint32(row[asnOffTagStart : asnOffTagStart+uint32ByteSize]))
	tagIDs := idx.sectionBytes(secTagIDs)
	out := make([]string, tagCount)
	for i := range tagCount {
		off := (tagStart + i) * uint16ByteSize
		tid := int(binary.LittleEndian.Uint16(tagIDs[off : off+uint16ByteSize]))
		out[i] = idx.tagDict[tid]
	}
	return out
}

func (idx *bgpToolsIndex) lookupASNPrefixRange(asn uint32) asnPrefixRange {
	row, ok := idx.searchASNRow(asn)
	if !ok {
		return asnPrefixRange{}
	}
	start := int(binary.LittleEndian.Uint32(row[asnOffPrefixStart : asnOffPrefixStart+uint32ByteSize]))
	count := int(binary.LittleEndian.Uint32(row[asnOffPrefixCount : asnOffPrefixCount+uint32ByteSize]))
	ipv4Count := int(binary.LittleEndian.Uint32(row[asnOffIPv4Count : asnOffIPv4Count+uint32ByteSize]))
	return asnPrefixRange{
		start:     start,
		end:       start + count,
		ipv4Count: ipv4Count,
	}
}

func (idx *bgpToolsIndex) asnPrefixID(orderIdx int) prefixID {
	raw := idx.sectionBytes(secASNOrder)
	off := orderIdx * uint32ByteSize
	return prefixID(binary.LittleEndian.Uint32(raw[off : off+uint32ByteSize]))
}

func (idx *bgpToolsIndex) prefixRecord(id prefixID) PrefixRecord {
	if id.isIPv6() {
		rowIdx := uint32(id &^ ipv6PrefixFlag)
		bits := findBoundBits(idx.sectionBytes(secV6Bounds), ipv6BitLen, rowIdx)
		hi, lo := idx.v6RowAddr(rowIdx)
		asn, hits := idx.v6RowPayload(rowIdx)
		var buf [ipv6ByteLen]byte
		binary.BigEndian.PutUint64(buf[:uint64ByteSize], hi)
		binary.BigEndian.PutUint64(buf[uint64ByteSize:], lo)
		return PrefixRecord{
			CIDR:   netip.PrefixFrom(netip.AddrFrom16(buf), bits).String(),
			ASN:    asn,
			Hits:   hits,
			Family: IPFamilyIPv6,
		}
	}
	rowIdx := uint32(id)
	bits := findBoundBits(idx.sectionBytes(secV4Bounds), ipv4BitLen, rowIdx)
	addr := idx.v4RowAddr(rowIdx)
	asn, hits := idx.v4RowPayload(rowIdx)
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], addr)
	return PrefixRecord{
		CIDR:   netip.PrefixFrom(netip.AddrFrom4(buf), bits).String(),
		ASN:    asn,
		Hits:   hits,
		Family: IPFamilyIPv4,
	}
}

func findBoundBits(boundsRaw []byte, maxBits int, rowIdx uint32) int {
	lo, hi := 0, maxBits
	for lo < hi {
		mid := lo + (hi-lo)/2
		off := (mid + 1) * uint32ByteSize
		end := binary.LittleEndian.Uint32(boundsRaw[off : off+uint32ByteSize])
		if rowIdx < end {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo
}

func (idx *bgpToolsIndex) lookupIP(addr netip.Addr) (prefix string, asn uint32, hits int) {
	if idx == nil || !addr.IsValid() || len(idx.data) == 0 {
		return "", 0, 0
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return idx.lookupIPv4(addr.As4())
	}
	return idx.lookupIPv6(addr.As16())
}

func (idx *bgpToolsIndex) lookupIPv4(raw [4]byte) (prefix string, asn uint32, hits int) {
	ipNum := binary.BigEndian.Uint32(raw[:])
	for bits := ipv4BitLen; bits >= 0; bits-- {
		lo := idx.v4Bound(bits)
		hi := idx.v4Bound(bits + 1)
		if lo >= hi {
			continue
		}
		masked := mask4Uint32(ipNum, bits)
		if bits == ipv4Slash24Bits {
			hi16 := int(masked >> ipv4HighShift)
			lo = idx.v4Slash24Offset(hi16)
			hi = idx.v4Slash24Offset(hi16 + 1)
			if lo >= hi {
				continue
			}
		}
		if rowIdx, ok := idx.searchV4UpperBound(lo, hi, masked); ok {
			rowASN, rowHits := idx.v4RowPayload(rowIdx)
			var buf [4]byte
			binary.BigEndian.PutUint32(buf[:], masked)
			return netip.PrefixFrom(netip.AddrFrom4(buf), bits).String(), rowASN, rowHits
		}
	}
	return "", 0, 0
}

func (idx *bgpToolsIndex) lookupIPv6(raw [ipv6ByteLen]byte) (prefix string, asn uint32, hits int) {
	ipHi := binary.BigEndian.Uint64(raw[:uint64ByteSize])
	ipLo := binary.BigEndian.Uint64(raw[uint64ByteSize:])
	for _, bits := range idx.v6NonEmptyBits {
		lo := idx.v6Bound(bits)
		hi := idx.v6Bound(bits + 1)
		if lo >= hi {
			continue
		}
		mHi, mLo := mask16Pair(ipHi, ipLo, bits)
		if rowIdx, ok := idx.searchV6UpperBound(lo, hi, mHi, mLo); ok {
			rowASN, rowHits := idx.v6RowPayload(rowIdx)
			var buf [ipv6ByteLen]byte
			binary.BigEndian.PutUint64(buf[:uint64ByteSize], mHi)
			binary.BigEndian.PutUint64(buf[uint64ByteSize:], mLo)
			return netip.PrefixFrom(netip.AddrFrom16(buf), bits).String(), rowASN, rowHits
		}
	}
	return "", 0, 0
}

func (idx *bgpToolsIndex) searchV4UpperBound(lo, hi, target uint32) (uint32, bool) {
	l, r := lo, hi
	for l < r {
		mid := l + (r-l)/2
		if idx.v4RowAddr(mid) <= target {
			l = mid + 1
		} else {
			r = mid
		}
	}
	if l <= lo {
		return 0, false
	}
	cand := l - 1
	if idx.v4RowAddr(cand) != target {
		return 0, false
	}
	return cand, true
}

func (idx *bgpToolsIndex) searchV6UpperBound(lo, hi uint32, targetHi, targetLo uint64) (uint32, bool) {
	l, r := lo, hi
	for l < r {
		mid := l + (r-l)/2
		rHi, rLo := idx.v6RowAddr(mid)
		if rHi < targetHi || (rHi == targetHi && rLo <= targetLo) {
			l = mid + 1
		} else {
			r = mid
		}
	}
	if l <= lo {
		return 0, false
	}
	cand := l - 1
	rHi, rLo := idx.v6RowAddr(cand)
	if rHi != targetHi || rLo != targetLo {
		return 0, false
	}
	return cand, true
}

func mask4Uint32(raw uint32, bits int) uint32 {
	if bits >= ipv4BitLen {
		return raw
	}
	if bits <= 0 {
		return 0
	}
	return raw & (^uint32(0) << uint(ipv4BitLen-bits))
}

func mask16Pair(hi, lo uint64, bits int) (uint64, uint64) {
	if bits <= 0 {
		return 0, 0
	}
	if bits >= ipv6BitLen {
		return hi, lo
	}
	if bits <= ipv6HalfBits {
		return hi & (^uint64(0) << uint(ipv6HalfBits-bits)), 0
	}
	return hi, lo & (^uint64(0) << uint(ipv6BitLen-bits))
}
