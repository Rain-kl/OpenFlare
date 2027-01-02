// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	fetchresource "github.com/Rain-kl/OpenFlare/tools/fetch-resource"
)

type asnMeta struct {
	ASN     uint32
	Name    string
	Class   string
	Country string
}

type tableEntry struct {
	CIDR string `json:"CIDR"`
	ASN  uint32 `json:"ASN"`
	Hits int    `json:"Hits"`
}

type prefixID uint32

const ipv6PrefixFlag prefixID = 1 << 31

func (id prefixID) isIPv6() bool {
	return id&ipv6PrefixFlag != 0
}

type asnPrefixRange struct {
	start, end int
	ipv4Count  int
}

const (
	bgpToolsDatasetCount   = 3
	bgpToolsLicense        = "bgp.tools (Attribution Required)"
	bgpToolsDefaultBaseURL = fetchresource.DefaultBaseURL
	csvMinColumns          = 2
	csvClassColIdx         = 2
	csvCountryColIdx       = 3
	csvClassMinCols        = 3
	csvCountryMinCols      = 4
	bgpTagsInitBufBytes    = 64 * 1024
	bgpTagsMaxBufBytes     = 8 * 1024 * 1024
	bgpTableMaxBufBytes    = 2 * 1024 * 1024
	bgpIdxWriteBufBytes    = 64 * 1024
	bgpIdxFilePerm         = 0o600
	tagLineMinFields       = 2
	ipv4BitLen             = 32
	ipv6BitLen             = 128
	ipv6ByteLen            = 16
)

type bgpLoadResult struct {
	index    *bgpToolsIndex
	statuses []DatasetFileStatus
	fp       [bgpIdxFingerprintLen]byte
	loadedOK bool
	reused   bool
}

type bgpResolvedSources struct {
	asnsStatus  DatasetFileStatus
	tagsStatus  DatasetFileStatus
	tableStatus DatasetFileStatus
	fingerprint [bgpIdxFingerprintLen]byte
	hasAnyFile  bool
}

// EnsureBGPToolsIndex ensures bgptools-index.bin in dir is up to date for the current datasets and manifest.
func EnsureBGPToolsIndex(dir string, manifest *Manifest) error {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return nil
	}
	sources := resolveBGPToolsSources(cleanDir, manifest)
	if !sources.hasAnyFile {
		_ = os.Remove(filepath.Join(cleanDir, bgpToolsIndexFilename))
		return nil
	}
	if existing, err := openBGPToolsIndexFile(cleanDir, sources.fingerprint); err == nil {
		existing.release()
		return nil
	}
	build := newBGPBuildState()
	if err := build.loadAll(&sources); err != nil {
		return err
	}
	compiled, err := build.compile(sources.fingerprint)
	if err != nil {
		return err
	}
	return writeCompiledBGPIndexFile(cleanDir, compiled)
}

func loadBGPToolsIndexIncremental(dir string, manifest *Manifest, prev *Snapshot) bgpLoadResult {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		reused := prev != nil && prev.dataDir == "" && prev.bgpLoadedOK && prev.bgp != nil
		idx := &bgpToolsIndex{}
		if reused {
			idx = prev.bgp
		}
		return bgpLoadResult{
			index:    idx,
			statuses: make([]DatasetFileStatus, 0, bgpToolsDatasetCount),
			loadedOK: true,
			reused:   reused,
		}
	}

	sources := resolveBGPToolsSources(cleanDir, manifest)
	if !sources.hasAnyFile {
		reused := prev != nil && prev.dataDir == cleanDir && prev.bgpLoadedOK && prev.bgp != nil && prev.bgpFP == sources.fingerprint
		idx := &bgpToolsIndex{}
		if reused {
			idx = prev.bgp
		}
		return bgpLoadResult{
			index:    idx,
			statuses: []DatasetFileStatus{sources.asnsStatus, sources.tagsStatus, sources.tableStatus},
			fp:       sources.fingerprint,
			loadedOK: true,
			reused:   reused,
		}
	}

	if prev != nil && prev.dataDir == cleanDir && prev.bgpLoadedOK && prev.bgp != nil && prev.bgpFP == sources.fingerprint {
		applyLoadedBGPCounts(&sources, prev.bgp.asnsRecordCount, prev.bgp.tagsRecordCount, prev.bgp.tableRecordCount)
		return bgpLoadResult{
			index:    prev.bgp,
			statuses: []DatasetFileStatus{sources.asnsStatus, sources.tagsStatus, sources.tableStatus},
			fp:       sources.fingerprint,
			loadedOK: true,
			reused:   true,
		}
	}

	if idx, err := openBGPToolsIndexFile(cleanDir, sources.fingerprint); err == nil {
		applyLoadedBGPCounts(&sources, idx.asnsRecordCount, idx.tagsRecordCount, idx.tableRecordCount)
		return bgpLoadResult{
			index:    idx,
			statuses: []DatasetFileStatus{sources.asnsStatus, sources.tagsStatus, sources.tableStatus},
			fp:       sources.fingerprint,
			loadedOK: true,
		}
	}

	return buildAndLoadBGPToolsIndex(cleanDir, &sources)
}

func buildAndLoadBGPToolsIndex(dir string, sources *bgpResolvedSources) bgpLoadResult {
	build := newBGPBuildState()
	parseErr := build.loadAll(sources)
	compiled, compileErr := build.compile(sources.fingerprint)
	if compileErr != nil {
		return bgpLoadResult{
			index:    &bgpToolsIndex{},
			statuses: []DatasetFileStatus{sources.asnsStatus, sources.tagsStatus, sources.tableStatus},
			fp:       sources.fingerprint,
		}
	}

	if parseErr == nil {
		if writeErr := writeCompiledBGPIndexFile(dir, compiled); writeErr == nil {
			if idx, openErr := openBGPToolsIndexFile(dir, sources.fingerprint); openErr == nil {
				return bgpLoadResult{
					index:    idx,
					statuses: []DatasetFileStatus{sources.asnsStatus, sources.tagsStatus, sources.tableStatus},
					fp:       sources.fingerprint,
					loadedOK: true,
				}
			}
		}
	}

	idx, memErr := openCompiledBGPIndexInMemory(compiled, sources.fingerprint)
	if memErr != nil {
		idx = &bgpToolsIndex{}
	}
	return bgpLoadResult{
		index:    idx,
		statuses: []DatasetFileStatus{sources.asnsStatus, sources.tagsStatus, sources.tableStatus},
		fp:       sources.fingerprint,
		loadedOK: parseErr == nil && memErr == nil,
	}
}

func applyLoadedBGPCounts(sources *bgpResolvedSources, asnsCnt, tagsCnt, tableCnt int) {
	if sources.asnsStatus.Path != "" {
		sources.asnsStatus.Loaded = true
		sources.asnsStatus.RecordCount = asnsCnt
	}
	if sources.tagsStatus.Path != "" {
		sources.tagsStatus.Loaded = true
		sources.tagsStatus.RecordCount = tagsCnt
	}
	if sources.tableStatus.Path != "" {
		sources.tableStatus.Loaded = true
		sources.tableStatus.RecordCount = tableCnt
	}
}

func resolveBGPToolsSources(dir string, manifest *Manifest) bgpResolvedSources {
	asnsSt, asnsInfo := initStatusFromManifestInfo(dir, manifest, "bgptools_asns", "bgptools-asns.csv", bgpToolsDefaultBaseURL+"/bgptools-asns.csv", bgpToolsLicense)
	tagsSt, tagsInfo := initStatusFromManifestInfo(dir, manifest, "bgptools_asn_tags", "bgptools-asn-tags.txt", bgpToolsDefaultBaseURL+"/bgptools-asn-tags.txt", bgpToolsLicense)
	tableSt, tableInfo := initStatusFromManifestInfo(dir, manifest, "bgptools_table", "bgptools-table.jsonl.gz", bgpToolsDefaultBaseURL+"/bgptools-table.jsonl.gz", bgpToolsLicense)
	if tableSt.Path == "" {
		alt, altInfo := initStatusFromManifestInfo(dir, manifest, "bgptools_table", "bgptools-table.jsonl", bgpToolsDefaultBaseURL+"/bgptools-table.jsonl.gz", bgpToolsLicense)
		if alt.Path != "" {
			tableSt = alt
			tableInfo = altInfo
		}
	}

	fp := computeBGPToolsFingerprint(
		manifest,
		asnsSt, asnsInfo,
		tagsSt, tagsInfo,
		tableSt, tableInfo,
	)
	hasAny := asnsSt.Path != "" || tagsSt.Path != "" || tableSt.Path != ""
	return bgpResolvedSources{
		asnsStatus:  asnsSt,
		tagsStatus:  tagsSt,
		tableStatus: tableSt,
		fingerprint: fp,
		hasAnyFile:  hasAny,
	}
}

func computeBGPToolsFingerprint(
	manifest *Manifest,
	asnsSt DatasetFileStatus, asnsInfo os.FileInfo,
	tagsSt DatasetFileStatus, tagsInfo os.FileInfo,
	tableSt DatasetFileStatus, tableInfo os.FileInfo,
) [bgpIdxFingerprintLen]byte {
	h := sha256.New()
	var buf [uint32ByteSize]byte
	binary.LittleEndian.PutUint32(buf[:], bgpIdxFormatVersion)
	_, _ = h.Write(buf[:])

	writeSourceFPPart(h, manifest, asnsSt, asnsInfo)
	writeSourceFPPart(h, manifest, tagsSt, tagsInfo)
	writeSourceFPPart(h, manifest, tableSt, tableInfo)

	var out [bgpIdxFingerprintLen]byte
	copy(out[:], h.Sum(nil))
	return out
}

func writeSourceFPPart(h io.Writer, manifest *Manifest, st DatasetFileStatus, info os.FileInfo) {
	_, _ = io.WriteString(h, st.Key)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, st.Path)
	_, _ = h.Write([]byte{0})
	var shaHex string
	if manifest != nil {
		if entry, ok := manifest.Datasets[st.Key]; ok {
			shaHex = entry.SHA256
		}
	}
	_, _ = io.WriteString(h, shaHex)
	_, _ = h.Write([]byte{0})
	const sourceFPMetaBytes = 3 * uint64ByteSize
	var buf [sourceFPMetaBytes]byte
	if info != nil {
		binary.LittleEndian.PutUint64(buf[0:uint64ByteSize], uint64(info.Size()))                              //nolint:gosec // file size >= 0
		binary.LittleEndian.PutUint64(buf[uint64ByteSize:2*uint64ByteSize], uint64(info.ModTime().UnixNano())) //nolint:gosec // bit pattern preserved
		binary.LittleEndian.PutUint64(buf[2*uint64ByteSize:sourceFPMetaBytes], fileIdentity(info))
	}
	_, _ = h.Write(buf[:])
}

func applyBGPToolsManifest(status *DatasetFileStatus, manifest *Manifest) {
	if manifest == nil {
		return
	}
	entry, ok := manifest.Datasets[status.Key]
	if !ok {
		return
	}
	if entry.Filename != "" {
		status.Filename = entry.Filename
	}
	if entry.SourceURL != "" {
		status.SourceURL = entry.SourceURL
	}
	if entry.License != "" {
		status.License = entry.License
	}
	if entry.FetchedAtUnix > 0 {
		t := time.Unix(entry.FetchedAtUnix, 0).UTC()
		status.UpdatedAt = &t
	}
}

func initStatusFromManifestInfo(dir string, manifest *Manifest, key, defaultFilename, defaultURL, defaultLicense string) (DatasetFileStatus, os.FileInfo) {
	status := DatasetFileStatus{
		Key:       key,
		Filename:  defaultFilename,
		SourceURL: defaultURL,
		License:   defaultLicense,
	}
	applyBGPToolsManifest(&status, manifest)
	p := filepath.Join(dir, status.Filename)
	info, err := os.Stat(p)
	if err == nil && !info.IsDir() && info.Size() > 0 {
		status.Path = p
		status.SizeBytes = info.Size()
		if status.UpdatedAt == nil {
			t := info.ModTime().UTC()
			status.UpdatedAt = &t
		}
		return status, info
	}
	return status, nil
}

type v4BuildRow struct {
	addr        uint32
	asn         uint32
	hits        int32
	bits        uint8
	sourceOrder uint32
}

type v6BuildRow struct {
	hi          uint64
	lo          uint64
	asn         uint32
	hits        int32
	bits        uint8
	sourceOrder uint32
}

type strSpan struct {
	off uint32
	len uint16
}

type asnTableBuildRow struct {
	asn         uint32
	nameOff     uint32
	nameLen     uint16
	classID     uint16
	countryID   uint16
	flags       uint16
	tagStart    uint32
	tagCount    uint16
	prefixStart uint32
	prefixCount uint32
	ipv4Count   uint32
}

type bgpBuildState struct {
	asns             map[uint32]asnMeta
	tags             map[uint32][]string
	v4Rows           []v4BuildRow
	v6Rows           []v6BuildRow
	nextSourceOrder  uint32
	asnsRecordCount  int
	tagsRecordCount  int
	tableRecordCount int
}

func newBGPBuildState() *bgpBuildState {
	return &bgpBuildState{
		asns: make(map[uint32]asnMeta),
		tags: make(map[uint32][]string),
	}
}

func (b *bgpBuildState) loadAll(sources *bgpResolvedSources) error {
	var firstErr error
	if sources.asnsStatus.Path != "" {
		cnt, err := b.loadASNsCSV(sources.asnsStatus.Path)
		b.asnsRecordCount = cnt
		if err != nil {
			sources.asnsStatus.Error = err.Error()
			firstErr = err
		} else {
			sources.asnsStatus.Loaded = true
			sources.asnsStatus.RecordCount = cnt
		}
	}
	if sources.tagsStatus.Path != "" {
		cnt, err := b.loadASNTagMembers(sources.tagsStatus.Path)
		b.tagsRecordCount = cnt
		if err != nil {
			sources.tagsStatus.Error = err.Error()
			if firstErr == nil {
				firstErr = err
			}
		} else {
			sources.tagsStatus.Loaded = true
			sources.tagsStatus.RecordCount = cnt
		}
	}
	if sources.tableStatus.Path != "" {
		cnt, err := b.loadRoutingTable(sources.tableStatus.Path)
		b.tableRecordCount = cnt
		if err != nil {
			sources.tableStatus.Error = err.Error()
			if firstErr == nil {
				firstErr = err
			}
		} else {
			sources.tableStatus.Loaded = true
			sources.tableStatus.RecordCount = cnt
		}
	}
	return firstErr
}

func (b *bgpBuildState) loadASNsCSV(path string) (int, error) {
	f, err := os.Open(path) //nolint:gosec // path is inside configured netintel directory
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()

	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true

	count := 0
	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, fmt.Errorf("parse asns csv: %w", err)
		}
		if len(rec) < csvMinColumns {
			continue
		}
		asn, ok := parseASNNumber(rec[0])
		if !ok || asn == 0 {
			continue
		}
		var class, cc string
		if len(rec) >= csvClassMinCols {
			class = strings.TrimSpace(rec[csvClassColIdx])
		}
		if len(rec) >= csvCountryMinCols {
			cc = strings.ToUpper(strings.TrimSpace(rec[csvCountryColIdx]))
		}
		b.asns[asn] = asnMeta{
			ASN:     asn,
			Name:    strings.TrimSpace(rec[1]),
			Class:   class,
			Country: cc,
		}
		count++
	}
	return count, nil
}

func (b *bgpBuildState) loadASNTagMembers(path string) (int, error) {
	f, err := os.Open(path) //nolint:gosec // path is inside configured netintel directory
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, bgpTagsInitBufBytes), bgpTagsMaxBufBytes)
	bindings := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < tagLineMinFields {
			continue
		}
		tag := strings.ToLower(strings.TrimSpace(parts[0]))
		for _, token := range strings.Split(parts[1], ",") {
			asn, ok := parseASNNumber(token)
			if !ok || asn == 0 {
				continue
			}
			b.tags[asn] = append(b.tags[asn], tag)
			bindings++
		}
	}
	if err := scanner.Err(); err != nil {
		return bindings, err
	}
	for asn := range b.tags {
		slices.Sort(b.tags[asn])
	}
	return bindings, nil
}

func (b *bgpBuildState) loadRoutingTable(path string) (int, error) {
	f, err := os.Open(path) //nolint:gosec // path is inside configured netintel directory
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()

	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return 0, fmt.Errorf("open gzip routing table: %w", err)
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, bgpTagsInitBufBytes), bgpTableMaxBufBytes)
	count := 0
	var item tableEntry
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		item = tableEntry{}
		if err := json.Unmarshal(line, &item); err != nil {
			continue
		}
		prefix, err := netip.ParsePrefix(strings.TrimSpace(item.CIDR))
		if err != nil || item.ASN == 0 {
			continue
		}
		if err := b.addRoutingPrefix(prefix.Masked(), item.ASN, item.Hits); err != nil {
			return count, err
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		return count, fmt.Errorf("scan routing table: %w", err)
	}
	return count, nil
}

func (b *bgpBuildState) addRoutingPrefix(prefix netip.Prefix, asn uint32, hits int) error {
	order := b.nextSourceOrder
	b.nextSourceOrder++
	clampedHits := clampHitsInt32(hits)
	addr, bits := prefix.Addr(), prefix.Bits()
	if addr.Is4() {
		if uint64(len(b.v4Rows)) >= uint64(ipv6PrefixFlag) {
			return fmt.Errorf("too many IPv4 routing prefixes")
		}
		raw := addr.As4()
		b.v4Rows = append(b.v4Rows, v4BuildRow{
			addr:        binary.BigEndian.Uint32(raw[:]),
			asn:         asn,
			hits:        clampedHits,
			bits:        uint8(bits), //nolint:gosec // valid IPv4 CIDR bits <= 32
			sourceOrder: order,
		})
		return nil
	}
	if uint64(len(b.v6Rows)) >= uint64(ipv6PrefixFlag) {
		return fmt.Errorf("too many IPv6 routing prefixes")
	}
	raw := addr.As16()
	b.v6Rows = append(b.v6Rows, v6BuildRow{
		hi:          binary.BigEndian.Uint64(raw[:uint64ByteSize]),
		lo:          binary.BigEndian.Uint64(raw[uint64ByteSize:]),
		asn:         asn,
		hits:        clampedHits,
		bits:        uint8(bits), //nolint:gosec // valid IPv6 CIDR bits <= 128
		sourceOrder: order,
	})
	return nil
}

func clampHitsInt32(hits int) int32 {
	if hits > math.MaxInt32 {
		return math.MaxInt32
	}
	if hits < math.MinInt32 {
		return math.MinInt32
	}
	return int32(hits)
}

type compiledBGPIndex struct {
	fingerprint      [bgpIdxFingerprintLen]byte
	asnsRecordCount  uint32
	tagsRecordCount  uint32
	tableRecordCount uint32
	v4Bounds         [v4BoundsCount]uint32
	v4Slash24        [v4Slash24Count]uint32
	v4Rows           []v4BuildRow
	v6Bounds         [v6BoundsCount]uint32
	v6Rows           []v6BuildRow
	asnOrder         []prefixID
	asnRows          []asnTableBuildRow
	tagIDs           []uint16
	classDict        []strSpan
	countryDict      []strSpan
	tagDict          []strSpan
	stringPool       []byte
}

func (b *bgpBuildState) compile(fp [bgpIdxFingerprintLen]byte) (*compiledBGPIndex, error) {
	if uint64(len(b.v4Rows))+uint64(len(b.v6Rows)) > math.MaxUint32 {
		return nil, fmt.Errorf("total routing prefixes exceed index limit")
	}
	sortV4AndV6BuildRows(b.v4Rows, b.v6Rows)

	out := &compiledBGPIndex{
		fingerprint:      fp,
		asnsRecordCount:  uint32(max(0, b.asnsRecordCount)),  //nolint:gosec // bounded record count
		tagsRecordCount:  uint32(max(0, b.tagsRecordCount)),  //nolint:gosec // bounded record count
		tableRecordCount: uint32(max(0, b.tableRecordCount)), //nolint:gosec // bounded record count
		v4Rows:           b.v4Rows,
		v6Rows:           b.v6Rows,
	}
	out.v4Bounds, out.v4Slash24 = buildV4IndexBounds(b.v4Rows)
	out.v6Bounds = buildV6IndexBounds(b.v6Rows)

	asnList, asnToIdx := b.collectSortedASNs()
	if err := out.buildASNOrderAndTable(b, asnList, asnToIdx); err != nil {
		return nil, err
	}
	return out, nil
}

func sortV4AndV6BuildRows(v4 []v4BuildRow, v6 []v6BuildRow) {
	slices.SortFunc(v4, func(a, c v4BuildRow) int {
		if d := cmp.Compare(a.bits, c.bits); d != 0 {
			return d
		}
		if d := cmp.Compare(a.addr, c.addr); d != 0 {
			return d
		}
		return cmp.Compare(a.sourceOrder, c.sourceOrder)
	})
	slices.SortFunc(v6, func(a, c v6BuildRow) int {
		if d := cmp.Compare(a.bits, c.bits); d != 0 {
			return d
		}
		if d := cmp.Compare(a.hi, c.hi); d != 0 {
			return d
		}
		if d := cmp.Compare(a.lo, c.lo); d != 0 {
			return d
		}
		return cmp.Compare(a.sourceOrder, c.sourceOrder)
	})
}

func buildV4IndexBounds(v4 []v4BuildRow) ([v4BoundsCount]uint32, [v4Slash24Count]uint32) {
	var bounds [v4BoundsCount]uint32
	cur := uint32(0)
	n4 := uint32(len(v4)) //nolint:gosec // checked < ipv6PrefixFlag
	for bits := 0; bits <= ipv4BitLen; bits++ {
		bounds[bits] = cur
		for cur < n4 && int(v4[cur].bits) == bits {
			cur++
		}
	}
	bounds[ipv4BitLen+1] = n4

	var slash24 [v4Slash24Count]uint32
	start24 := bounds[ipv4Slash24Bits]
	end24 := bounds[ipv4Slash24Bits+1]
	pos := start24
	for hi16 := 0; hi16 < v4Slash24Count-1; hi16++ {
		slash24[hi16] = pos
		for pos < end24 && int(v4[pos].addr>>ipv4HighShift) == hi16 {
			pos++
		}
	}
	slash24[v4Slash24Count-1] = end24
	return bounds, slash24
}

func buildV6IndexBounds(v6 []v6BuildRow) [v6BoundsCount]uint32 {
	var bounds [v6BoundsCount]uint32
	cur := uint32(0)
	n6 := uint32(len(v6)) //nolint:gosec // checked < ipv6PrefixFlag
	for bits := 0; bits <= ipv6BitLen; bits++ {
		bounds[bits] = cur
		for cur < n6 && int(v6[cur].bits) == bits {
			cur++
		}
	}
	bounds[ipv6BitLen+1] = n6
	return bounds
}

func (b *bgpBuildState) collectSortedASNs() ([]uint32, map[uint32]uint32) {
	seen := make(map[uint32]struct{}, len(b.asns)+len(b.tags))
	for asn := range b.asns {
		seen[asn] = struct{}{}
	}
	for asn := range b.tags {
		seen[asn] = struct{}{}
	}
	for i := range b.v4Rows {
		seen[b.v4Rows[i].asn] = struct{}{}
	}
	for i := range b.v6Rows {
		seen[b.v6Rows[i].asn] = struct{}{}
	}
	list := make([]uint32, 0, len(seen))
	for asn := range seen {
		list = append(list, asn)
	}
	slices.Sort(list)
	toIdx := make(map[uint32]uint32, len(list))
	for i, asn := range list {
		toIdx[asn] = uint32(i) //nolint:gosec // distinct uint32 ASNs fit in uint32
	}
	return list, toIdx
}

type poolBuilder struct {
	pool    []byte
	intern  map[string]strSpan
	classes map[string]uint16
	country map[string]uint16
	tags    map[string]uint16
}

func newPoolBuilder() *poolBuilder {
	return &poolBuilder{
		intern:  make(map[string]strSpan),
		classes: make(map[string]uint16),
		country: make(map[string]uint16),
		tags:    make(map[string]uint16),
	}
}

func (p *poolBuilder) addString(s string) (strSpan, error) {
	if s == "" {
		return strSpan{}, nil
	}
	if span, ok := p.intern[s]; ok {
		return span, nil
	}
	strLen := min(len(s), math.MaxUint16)
	trimmed := s[:strLen]
	if uint64(len(p.pool))+uint64(strLen) > math.MaxUint32 {
		return strSpan{}, fmt.Errorf("bgp string pool exceeds 4 GiB limit")
	}
	span := strSpan{
		off: uint32(len(p.pool)), //nolint:gosec // checked <= math.MaxUint32
		len: uint16(strLen),      //nolint:gosec // bounded by math.MaxUint16
	}
	p.pool = append(p.pool, trimmed...)
	p.intern[trimmed] = span
	return span, nil
}

func (p *poolBuilder) internDictID(s string, m map[string]uint16, dict *[]strSpan, oneBased bool) (uint16, error) {
	if s == "" && oneBased {
		return 0, nil
	}
	if id, ok := m[s]; ok {
		return id, nil
	}
	span, err := p.addString(s)
	if err != nil {
		return 0, err
	}
	idx := len(*dict)
	if oneBased {
		idx++
	}
	if idx > math.MaxUint16 {
		return 0, fmt.Errorf("bgp dictionary exceeds uint16 limit")
	}
	*dict = append(*dict, span)
	id := uint16(idx) //nolint:gosec // checked <= math.MaxUint16
	m[s] = id
	return id, nil
}

func (c *compiledBGPIndex) buildASNOrderAndTable(b *bgpBuildState, asnList []uint32, asnToIdx map[uint32]uint32) error {
	prefixCounts := make([]uint32, len(asnList))
	v4Counts := make([]uint32, len(asnList))
	for i := range b.v4Rows {
		idx := asnToIdx[b.v4Rows[i].asn]
		prefixCounts[idx]++
		v4Counts[idx]++
	}
	for i := range b.v6Rows {
		idx := asnToIdx[b.v6Rows[i].asn]
		prefixCounts[idx]++
	}

	prefixStarts := make([]uint32, len(asnList))
	var orderOffset uint32
	for i, cnt := range prefixCounts {
		prefixStarts[i] = orderOffset
		orderOffset += cnt
	}

	asnOrder := make([]prefixID, orderOffset)
	writePos := slices.Clone(prefixStarts)
	for i := range b.v4Rows {
		idx := asnToIdx[b.v4Rows[i].asn]
		asnOrder[writePos[idx]] = prefixID(i) //nolint:gosec // checked < ipv6PrefixFlag
		writePos[idx]++
	}
	for i := range b.v6Rows {
		idx := asnToIdx[b.v6Rows[i].asn]
		asnOrder[writePos[idx]] = ipv6PrefixFlag | prefixID(i) //nolint:gosec // checked < ipv6PrefixFlag
		writePos[idx]++
	}

	sortASNPrefixSlices(asnOrder, prefixStarts, prefixCounts, b.v4Rows, b.v6Rows)

	pb := newPoolBuilder()
	c.asnRows = make([]asnTableBuildRow, len(asnList))
	for i, asn := range asnList {
		row := asnTableBuildRow{
			asn:         asn,
			prefixStart: prefixStarts[i],
			prefixCount: prefixCounts[i],
			ipv4Count:   v4Counts[i],
		}
		if meta, hasMeta := b.asns[asn]; hasMeta {
			row.flags |= asnFlagHasMeta
			nameSpan, err := pb.addString(meta.Name)
			if err != nil {
				return err
			}
			row.nameOff = nameSpan.off
			row.nameLen = nameSpan.len
			if row.classID, err = pb.internDictID(meta.Class, pb.classes, &c.classDict, true); err != nil {
				return err
			}
			if row.countryID, err = pb.internDictID(meta.Country, pb.country, &c.countryDict, true); err != nil {
				return err
			}
		}
		if tags := b.tags[asn]; len(tags) > 0 {
			tagStart := len(c.tagIDs)
			tagCnt := min(len(tags), math.MaxUint16)
			if uint64(tagStart)+uint64(tagCnt) > math.MaxUint32 {
				return fmt.Errorf("tag bindings exceed uint32 limit")
			}
			row.tagStart = uint32(tagStart) //nolint:gosec // checked above
			row.tagCount = uint16(tagCnt)   //nolint:gosec // bounded by math.MaxUint16
			for j := range tagCnt {
				tid, err := pb.internDictID(tags[j], pb.tags, &c.tagDict, false)
				if err != nil {
					return err
				}
				c.tagIDs = append(c.tagIDs, tid)
			}
		}
		c.asnRows[i] = row
	}
	c.asnOrder = asnOrder
	c.stringPool = pb.pool
	return nil
}

type cidrTieItem struct {
	cidr string
	id   prefixID
}

func sortASNPrefixSlices(
	asnOrder []prefixID,
	starts []uint32,
	counts []uint32,
	v4 []v4BuildRow,
	v6 []v6BuildRow,
) {
	var tieScratch []cidrTieItem
	rowHits := func(id prefixID) int32 {
		if id.isIPv6() {
			return v6[id&^ipv6PrefixFlag].hits
		}
		return v4[id].hits
	}
	formatCIDR := func(id prefixID) string {
		if id.isIPv6() {
			r := v6[id&^ipv6PrefixFlag]
			var buf [ipv6ByteLen]byte
			binary.BigEndian.PutUint64(buf[:uint64ByteSize], r.hi)
			binary.BigEndian.PutUint64(buf[uint64ByteSize:], r.lo)
			return netip.PrefixFrom(netip.AddrFrom16(buf), int(r.bits)).String()
		}
		r := v4[id]
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], r.addr)
		return netip.PrefixFrom(netip.AddrFrom4(buf), int(r.bits)).String()
	}

	for i, cnt := range counts {
		if cnt <= 1 {
			continue
		}
		slice := asnOrder[starts[i] : starts[i]+cnt]
		slices.SortFunc(slice, func(a, b prefixID) int {
			return cmp.Compare(rowHits(b), rowHits(a))
		})
		for runStart := 0; runStart < len(slice); {
			h := rowHits(slice[runStart])
			runEnd := runStart + 1
			for runEnd < len(slice) && rowHits(slice[runEnd]) == h {
				runEnd++
			}
			if runEnd-runStart > 1 {
				tieScratch = tieScratch[:0]
				for j := runStart; j < runEnd; j++ {
					id := slice[j]
					tieScratch = append(tieScratch, cidrTieItem{cidr: formatCIDR(id), id: id})
				}
				slices.SortFunc(tieScratch, func(a, b cidrTieItem) int {
					return strings.Compare(a.cidr, b.cidr)
				})
				for j, item := range tieScratch {
					slice[runStart+j] = item.id
				}
			}
			runStart = runEnd
		}
	}
}

func (c *compiledBGPIndex) computeSectionLayout() ([bgpIdxSectionCount]uint64, [bgpIdxSectionCount]uint64) {
	sizes := [bgpIdxSectionCount]uint64{
		secV4Bounds:    uint64(len(c.v4Bounds)) * uint64(uint32ByteSize),
		secV4Slash24:   uint64(len(c.v4Slash24)) * uint64(uint32ByteSize),
		secV4Rows:      uint64(len(c.v4Rows)) * uint64(v4RowByteSize),
		secV6Bounds:    uint64(len(c.v6Bounds)) * uint64(uint32ByteSize),
		secV6Rows:      uint64(len(c.v6Rows)) * uint64(v6RowByteSize),
		secASNOrder:    uint64(len(c.asnOrder)) * uint64(uint32ByteSize),
		secASNTable:    uint64(len(c.asnRows)) * uint64(asnRowByteSize),
		secTagIDs:      uint64(len(c.tagIDs)) * uint64(uint16ByteSize),
		secClassDict:   uint64(len(c.classDict)) * uint64(dictEntrySize),
		secCountryDict: uint64(len(c.countryDict)) * uint64(dictEntrySize),
		secTagDict:     uint64(len(c.tagDict)) * uint64(dictEntrySize),
		secStringPool:  uint64(len(c.stringPool)),
	}
	var offsets [bgpIdxSectionCount]uint64
	cur := uint64(bgpIdxHeaderSize)
	for i := range bgpIdxSectionCount {
		offsets[i] = cur
		cur += sizes[i]
	}
	return offsets, sizes
}

func writeCompiledBGPIndexFile(dir string, c *compiledBGPIndex) error {
	dest := filepath.Join(dir, bgpToolsIndexFilename)
	tmpFile, err := os.CreateTemp(dir, "bgptools-index-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmpFile.Chmod(bgpIdxFilePerm); err != nil {
		cleanup()
		return err
	}
	bw := bufio.NewWriterSize(tmpFile, bgpIdxWriteBufBytes)
	if err := writeCompiledBGPIndex(bw, c); err != nil {
		cleanup()
		return err
	}
	if err := bw.Flush(); err != nil {
		cleanup()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func openCompiledBGPIndexInMemory(c *compiledBGPIndex, expectedFP [bgpIdxFingerprintLen]byte) (*bgpToolsIndex, error) {
	var buf bytes.Buffer
	if err := writeCompiledBGPIndex(&buf, c); err != nil {
		return nil, err
	}
	handle := newMmapHandle(buf.Bytes(), nil)
	idx, err := openBGPToolsIndexFromHandle(handle, expectedFP)
	if err != nil {
		handle.release()
		return nil, err
	}
	return idx, nil
}

func writeCompiledBGPIndex(w io.Writer, c *compiledBGPIndex) error {
	offsets, sizes := c.computeSectionLayout()
	var hdr [bgpIdxHeaderSize]byte
	copy(hdr[hdrOffMagic:hdrOffMagic+bgpIdxMagicLen], bgpIdxMagic)
	binary.LittleEndian.PutUint32(hdr[hdrOffVersion:hdrOffVersion+uint32ByteSize], bgpIdxFormatVersion)
	copy(hdr[hdrOffFingerprint:hdrOffFingerprint+bgpIdxFingerprintLen], c.fingerprint[:])
	binary.LittleEndian.PutUint32(hdr[hdrOffASNsRecordCount:hdrOffASNsRecordCount+uint32ByteSize], c.asnsRecordCount)
	binary.LittleEndian.PutUint32(hdr[hdrOffTagsRecordCount:hdrOffTagsRecordCount+uint32ByteSize], c.tagsRecordCount)
	binary.LittleEndian.PutUint32(hdr[hdrOffTableRecordCount:hdrOffTableRecordCount+uint32ByteSize], c.tableRecordCount)
	binary.LittleEndian.PutUint32(hdr[hdrOffV4Count:hdrOffV4Count+uint32ByteSize], uint32(len(c.v4Rows)))           //nolint:gosec // checked < ipv6PrefixFlag
	binary.LittleEndian.PutUint32(hdr[hdrOffV6Count:hdrOffV6Count+uint32ByteSize], uint32(len(c.v6Rows)))           //nolint:gosec // checked < ipv6PrefixFlag
	binary.LittleEndian.PutUint32(hdr[hdrOffASNCount:hdrOffASNCount+uint32ByteSize], uint32(len(c.asnRows)))        //nolint:gosec // distinct uint32 ASNs
	binary.LittleEndian.PutUint32(hdr[hdrOffTagBindCount:hdrOffTagBindCount+uint32ByteSize], uint32(len(c.tagIDs))) //nolint:gosec // checked <= math.MaxUint32
	for i := range bgpIdxSectionCount {
		descOff := hdrOffSections + i*bgpIdxSectionDescBytes
		binary.LittleEndian.PutUint64(hdr[descOff:descOff+uint64ByteSize], offsets[i])
		binary.LittleEndian.PutUint64(hdr[descOff+uint64ByteSize:descOff+bgpIdxSectionDescBytes], sizes[i])
	}
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if err := writeUint32SliceLE(w, c.v4Bounds[:]); err != nil {
		return err
	}
	if err := writeUint32SliceLE(w, c.v4Slash24[:]); err != nil {
		return err
	}
	if err := writeV4BuildRows(w, c.v4Rows); err != nil {
		return err
	}
	if err := writeUint32SliceLE(w, c.v6Bounds[:]); err != nil {
		return err
	}
	if err := writeV6BuildRows(w, c.v6Rows); err != nil {
		return err
	}
	if err := writePrefixIDs(w, c.asnOrder); err != nil {
		return err
	}
	if err := writeASNBuildRows(w, c.asnRows); err != nil {
		return err
	}
	if err := writeUint16SliceLE(w, c.tagIDs); err != nil {
		return err
	}
	if err := writeDictSpans(w, c.classDict); err != nil {
		return err
	}
	if err := writeDictSpans(w, c.countryDict); err != nil {
		return err
	}
	if err := writeDictSpans(w, c.tagDict); err != nil {
		return err
	}
	_, err := w.Write(c.stringPool)
	return err
}

func writeUint32SliceLE(w io.Writer, vals []uint32) error {
	var buf [uint32ByteSize]byte
	for _, v := range vals {
		binary.LittleEndian.PutUint32(buf[:], v)
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func writePrefixIDs(w io.Writer, vals []prefixID) error {
	var buf [uint32ByteSize]byte
	for _, v := range vals {
		binary.LittleEndian.PutUint32(buf[:], uint32(v))
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func writeUint16SliceLE(w io.Writer, vals []uint16) error {
	var buf [uint16ByteSize]byte
	for _, v := range vals {
		binary.LittleEndian.PutUint16(buf[:], v)
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func writeV4BuildRows(w io.Writer, rows []v4BuildRow) error {
	var buf [v4RowByteSize]byte
	for i := range rows {
		r := rows[i]
		binary.LittleEndian.PutUint32(buf[0:uint32ByteSize], r.addr)
		binary.LittleEndian.PutUint32(buf[v4RowOffASN:v4RowOffASN+uint32ByteSize], r.asn)
		binary.LittleEndian.PutUint32(buf[v4RowOffHits:v4RowOffHits+uint32ByteSize], uint32(r.hits)) //nolint:gosec // int32 bit pattern
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func writeV6BuildRows(w io.Writer, rows []v6BuildRow) error {
	var buf [v6RowByteSize]byte
	for i := range rows {
		r := rows[i]
		binary.LittleEndian.PutUint64(buf[0:uint64ByteSize], r.hi)
		binary.LittleEndian.PutUint64(buf[v6RowOffLo:v6RowOffLo+uint64ByteSize], r.lo)
		binary.LittleEndian.PutUint32(buf[v6RowOffASN:v6RowOffASN+uint32ByteSize], r.asn)
		binary.LittleEndian.PutUint32(buf[v6RowOffHits:v6RowOffHits+uint32ByteSize], uint32(r.hits)) //nolint:gosec // int32 bit pattern
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func writeASNBuildRows(w io.Writer, rows []asnTableBuildRow) error {
	var buf [asnRowByteSize]byte
	for i := range rows {
		r := rows[i]
		binary.LittleEndian.PutUint32(buf[asnOffASN:asnOffASN+uint32ByteSize], r.asn)
		binary.LittleEndian.PutUint32(buf[asnOffNameOff:asnOffNameOff+uint32ByteSize], r.nameOff)
		binary.LittleEndian.PutUint16(buf[asnOffNameLen:asnOffNameLen+uint16ByteSize], r.nameLen)
		binary.LittleEndian.PutUint16(buf[asnOffClassID:asnOffClassID+uint16ByteSize], r.classID)
		binary.LittleEndian.PutUint16(buf[asnOffCountryID:asnOffCountryID+uint16ByteSize], r.countryID)
		binary.LittleEndian.PutUint16(buf[asnOffFlags:asnOffFlags+uint16ByteSize], r.flags)
		binary.LittleEndian.PutUint32(buf[asnOffTagStart:asnOffTagStart+uint32ByteSize], r.tagStart)
		binary.LittleEndian.PutUint16(buf[asnOffTagCount:asnOffTagCount+uint16ByteSize], r.tagCount)
		binary.LittleEndian.PutUint16(buf[asnOffTagCount+uint16ByteSize:asnOffPrefixStart], 0)
		binary.LittleEndian.PutUint32(buf[asnOffPrefixStart:asnOffPrefixStart+uint32ByteSize], r.prefixStart)
		binary.LittleEndian.PutUint32(buf[asnOffPrefixCount:asnOffPrefixCount+uint32ByteSize], r.prefixCount)
		binary.LittleEndian.PutUint32(buf[asnOffIPv4Count:asnOffIPv4Count+uint32ByteSize], r.ipv4Count)
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func writeDictSpans(w io.Writer, spans []strSpan) error {
	var buf [dictEntrySize]byte
	for _, sp := range spans {
		binary.LittleEndian.PutUint32(buf[0:uint32ByteSize], sp.off)
		binary.LittleEndian.PutUint16(buf[dictEntryOffLen:dictEntryOffLen+uint16ByteSize], sp.len)
		binary.LittleEndian.PutUint16(buf[dictEntryOffLen+uint16ByteSize:dictEntrySize], 0)
		if _, err := w.Write(buf[:]); err != nil {
			return err
		}
	}
	return nil
}

func parseASNNumber(raw string) (uint32, bool) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(strings.ToUpper(trimmed), "AS")
	if trimmed == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(trimmed, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}
