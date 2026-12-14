// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"encoding/json"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// Snapshot holds an immutable set of loaded NetIntel databases.
type Snapshot struct {
	dataDir       string
	manifest      *Manifest
	mmdb          *mmdbBundle
	mmdbCountryFP datasetFileFingerprint
	mmdbCityFP    datasetFileFingerprint
	mmdbASNFP     datasetFileFingerprint
	bgp           *bgpToolsIndex
	bgpFP         [bgpIdxFingerprintLen]byte
	bgpLoadedOK   bool
	caida         *caidaGraph
	caidaFP       datasetFileFingerprint
	caidaEdgeCnt  int
	caidaLoadedOK bool
	statuses      []DatasetFileStatus
}

func (s *Snapshot) release() {
	if s == nil {
		return
	}
	s.mmdb.release()
	s.bgp.release()
}

// Manager serves concurrent lock-free network intelligence queries and supports atomic reloads.
type Manager struct {
	reloadMu sync.Mutex
	mu       sync.RWMutex
	snap     atomic.Pointer[Snapshot]
	gen      atomic.Uint64
}

// NewManager creates an empty NetIntel Manager.
func NewManager() *Manager {
	m := &Manager{}
	m.snap.Store(&Snapshot{
		bgp:   &bgpToolsIndex{},
		caida: &caidaGraph{},
	})
	return m
}

// Generation returns a monotonically increasing counter bumped whenever the active snapshot changes.
func (m *Manager) Generation() uint64 {
	if m == nil {
		return 0
	}
	return m.gen.Load()
}

// LoadFromDir loads all available datasets from dir (with fallbackCountryBytes if no GeoIP Country/City MMDB exists on disk)
// and atomically swaps the active snapshot.
func (m *Manager) LoadFromDir(dir string, fallbackCountryBytes []byte) error {
	_, err := m.LoadFromDirChanged(dir, fallbackCountryBytes)
	return err
}

// LoadFromDirChanged reloads datasets incrementally from dir and reports whether the active snapshot changed.
func (m *Manager) LoadFromDirChanged(dir string, fallbackCountryBytes []byte) (bool, error) {
	return m.LoadFromDirLazyChanged(dir, func() []byte { return fallbackCountryBytes })
}

// LoadFromDirLazyChanged reloads datasets incrementally from dir, invoking fallbackCountryFn only when no
// on-disk Country MMDB is available, and reports whether the active snapshot changed.
func (m *Manager) LoadFromDirLazyChanged(dir string, fallbackCountryFn func() []byte) (bool, error) {
	if m == nil {
		return false, nil
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()

	cleanDir := strings.TrimSpace(dir)
	var manifest *Manifest
	if cleanDir != "" {
		raw, err := os.ReadFile(filepath.Join(cleanDir, "manifest.json")) //nolint:gosec // path is inside configured netintel directory
		if err == nil {
			var parsed Manifest
			if json.Unmarshal(raw, &parsed) == nil {
				manifest = &parsed
			}
		}
	}

	prev := m.snap.Load()
	mmdbRes := loadMMDBBundleIncremental(cleanDir, manifest, fallbackCountryFn, prev)
	bgpRes := loadBGPToolsIndexIncremental(cleanDir, manifest, prev)
	caidaRes := loadCAIDAGraphIncremental(cleanDir, manifest, prev)

	statuses := make([]DatasetFileStatus, 0, len(mmdbRes.statuses)+len(bgpRes.statuses)+1)
	statuses = append(statuses, mmdbRes.statuses...)
	statuses = append(statuses, bgpRes.statuses...)
	statuses = append(statuses, caidaRes.status)

	if prev != nil && prev.dataDir == cleanDir &&
		mmdbRes.allReused() && bgpRes.reused && caidaRes.reused &&
		datasetStatusesEqual(prev.statuses, statuses) {
		return false, nil
	}

	mmdbRes.retainReused()
	if bgpRes.reused && bgpRes.index != nil {
		bgpRes.index.retain()
	}

	next := &Snapshot{
		dataDir:       cleanDir,
		manifest:      manifest,
		mmdb:          mmdbRes.bundle,
		mmdbCountryFP: mmdbRes.countryFP,
		mmdbCityFP:    mmdbRes.cityFP,
		mmdbASNFP:     mmdbRes.asnFP,
		bgp:           bgpRes.index,
		bgpFP:         bgpRes.fp,
		bgpLoadedOK:   bgpRes.loadedOK,
		caida:         caidaRes.graph,
		caidaFP:       caidaRes.fp,
		caidaEdgeCnt:  caidaRes.edgeCount,
		caidaLoadedOK: caidaRes.loadedOK,
		statuses:      statuses,
	}

	m.mu.Lock()
	old := m.snap.Swap(next)
	m.gen.Add(1)
	m.mu.Unlock()

	old.release()
	return true, nil
}

func datasetStatusesEqual(a, b []DatasetFileStatus) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !datasetStatusEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func datasetStatusEqual(a, b DatasetFileStatus) bool {
	if a.Key != b.Key ||
		a.Filename != b.Filename ||
		a.Loaded != b.Loaded ||
		a.Path != b.Path ||
		a.SizeBytes != b.SizeBytes ||
		a.RecordCount != b.RecordCount ||
		a.SourceURL != b.SourceURL ||
		a.License != b.License ||
		a.Error != b.Error {
		return false
	}
	if a.UpdatedAt == nil || b.UpdatedAt == nil {
		return a.UpdatedAt == b.UpdatedAt
	}
	return a.UpdatedAt.Equal(*b.UpdatedAt)
}

// DataDir returns the currently loaded NetIntel directory path.
func (m *Manager) DataDir() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil {
		return ""
	}
	return s.dataDir
}

// Statuses returns a copy of all dataset file load statuses.
func (m *Manager) Statuses() []DatasetFileStatus {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil || len(s.statuses) == 0 {
		return nil
	}
	out := make([]DatasetFileStatus, len(s.statuses))
	copy(out, s.statuses)
	return out
}

// Close releases all loaded memory-mapped datasets and readers.
func (m *Manager) Close() error {
	m.Unload()
	return nil
}

// Unload drops any loaded NetIntel datasets and replaces the active snapshot with an empty one.
// Returns true when previously loaded datasets or statuses were released.
func (m *Manager) Unload() bool {
	if m == nil {
		return false
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()

	s := m.snap.Load()
	wasLoaded := s != nil && (s.dataDir != "" ||
		s.manifest != nil ||
		s.mmdb.hasLoaded() ||
		s.bgp.hasData() ||
		(s.caida != nil && (len(s.caida.peers) > 0 || len(s.caida.relations) > 0)) ||
		len(s.statuses) > 0)

	empty := &Snapshot{
		bgp:   &bgpToolsIndex{},
		caida: &caidaGraph{},
	}
	m.mu.Lock()
	old := m.snap.Swap(empty)
	if wasLoaded {
		m.gen.Add(1)
	}
	m.mu.Unlock()

	old.release()
	return wasLoaded
}

// LookupIP resolves geolocation, ASN, tags, and BGP routing prefix metadata for rawIP.
func (m *Manager) LookupIP(rawIP string) *IPLookupResult {
	if m == nil {
		return nil
	}
	trimmed := strings.TrimSpace(rawIP)
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return nil
	}
	addr = addr.Unmap()
	stdIP := net.ParseIP(addr.String())
	if stdIP == nil {
		return nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil {
		return nil
	}

	res := &IPLookupResult{
		IP:          addr.String(),
		ASNTags:     []string{},
		DataSources: []string{},
	}

	geo := s.mmdb.lookupGeo(stdIP)
	res.ContinentCode = geo.continentCode
	res.CountryISO = geo.countryISO
	res.CountryName = geo.countryName
	res.RegionCode = geo.regionCode
	res.CityName = geo.cityName
	res.Latitude = geo.latitude
	res.Longitude = geo.longitude
	res.AccuracyRadiusKm = geo.accuracyRadiusKm
	res.GeoSource = geo.geoSource
	if geo.countryISO != "" || geo.latitude != nil {
		res.DataSources = append(res.DataSources, "mmdb_geo")
	}

	prefix, tableASN, hits := s.bgp.lookupIP(addr)
	res.Prefix = prefix
	res.PrefixHits = hits
	if tableASN > 0 {
		res.ASN = tableASN
		res.DataSources = append(res.DataSources, "bgp.tools")
	}

	mmdbASN, mmdbOrg := s.mmdb.lookupASN(stdIP)
	if res.ASN == 0 && mmdbASN > 0 {
		res.ASN = mmdbASN
	}
	if mmdbASN > 0 {
		res.DataSources = append(res.DataSources, "mmdb_asn")
	}

	populateASNMetadata(s, res, mmdbOrg)
	res.AnycastStatus = EvaluateAnycastStatus(addr, geo.isAnycast, res.ASNTags)
	if res.GeoSource == "" {
		res.GeoSource = GeoSourceUnknown
	}
	return res
}

func populateASNMetadata(s *Snapshot, res *IPLookupResult, mmdbOrg string) {
	if res.ASN == 0 {
		return
	}
	if meta, ok := s.bgp.lookupASNMeta(res.ASN); ok {
		res.ASNName = meta.Name
		res.ASNClass = meta.Class
		res.ASNCountry = meta.Country
	}
	if res.ASNName == "" {
		res.ASNName = mmdbOrg
	}
	if tags := s.bgp.lookupASNTags(res.ASN); len(tags) > 0 {
		res.ASNTags = tags
	}
	if res.CountryISO == "" && res.ASNCountry != "" {
		res.CountryISO = res.ASNCountry
		res.CountryName = res.ASNCountry
		if res.GeoSource == "" || res.GeoSource == GeoSourceUnknown {
			res.GeoSource = GeoSourceASNCountry
		}
	}
}

// LookupASN returns metadata and summary statistics for asn.
func (m *Manager) LookupASN(asn uint32) *ASNInfo {
	if m == nil || asn == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil {
		return nil
	}
	meta, hasMeta := s.bgp.lookupASNMeta(asn)
	prefixes := s.bgp.lookupASNPrefixRange(asn)
	tags := s.bgp.lookupASNTags(asn)
	neighborCount := s.caida.degree(asn)
	if !hasMeta && prefixes.start == prefixes.end && len(tags) == 0 && neighborCount == 0 {
		return nil
	}
	if tags == nil {
		tags = []string{}
	}
	return &ASNInfo{
		ASN:          asn,
		Name:         meta.Name,
		Class:        meta.Class,
		Country:      meta.Country,
		Tags:         tags,
		IPv4Prefixes: prefixes.ipv4Count,
		IPv6Prefixes: prefixes.end - prefixes.start - prefixes.ipv4Count,
		NeighborCnt:  neighborCount,
	}
}

const maxASNPrefixPageSize = 200

// ListASNPrefixes returns paginated prefixes announced by asn, optionally filtered by family ("ipv4" or "ipv6").
func (m *Manager) ListASNPrefixes(asn uint32, family string, page, pageSize int) ([]PrefixRecord, int) {
	if m == nil || asn == 0 {
		return nil, 0
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > maxASNPrefixPageSize {
		pageSize = maxASNPrefixPageSize
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil {
		return nil, 0
	}
	fam := strings.ToLower(strings.TrimSpace(family))
	prefixes := s.bgp.lookupASNPrefixRange(asn)
	total := prefixes.end - prefixes.start
	switch fam {
	case "", "all":
	case IPFamilyIPv4:
		total = prefixes.ipv4Count
	case IPFamilyIPv6:
		total -= prefixes.ipv4Count
	default:
		return []PrefixRecord{}, 0
	}
	if page-1 > math.MaxInt/pageSize {
		return []PrefixRecord{}, total
	}
	start := (page - 1) * pageSize
	if start >= total {
		return []PrefixRecord{}, total
	}
	limit := min(pageSize, total-start)
	out := make([]PrefixRecord, 0, limit)
	if fam == "" || fam == "all" {
		for i := prefixes.start + start; i < prefixes.start+start+limit; i++ {
			out = append(out, s.bgp.prefixRecord(s.bgp.asnPrefixID(i)))
		}
		return out, total
	}

	wantIPv6 := fam == IPFamilyIPv6
	for i := prefixes.start; i < prefixes.end; i++ {
		id := s.bgp.asnPrefixID(i)
		if id.isIPv6() != wantIPv6 {
			continue
		}
		if start > 0 {
			start--
			continue
		}
		out = append(out, s.bgp.prefixRecord(id))
		if len(out) == limit {
			break
		}
	}
	return out, total
}

// LookupASNeighbors returns CAIDA-derived neighbor relationships enriched with bgp.tools ASN metadata.
func (m *Manager) LookupASNeighbors(asn uint32, limit int) []ASRelation {
	if m == nil || asn == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil {
		return nil
	}
	start, end := s.caida.neighborBounds(asn)
	raw := s.caida.peers[start:end]
	if len(raw) == 0 {
		return []ASRelation{}
	}
	if limit <= 0 || limit > len(raw) {
		limit = len(raw)
	}
	out := make([]ASRelation, 0, limit)
	for i, peer := range raw[:limit] {
		meta, _ := s.bgp.lookupASNMeta(peer)
		rel := ASRelation{
			PeerASN:     peer,
			PeerName:    meta.Name,
			PeerCountry: meta.Country,
			PeerClass:   meta.Class,
			Relation:    caidaRelationNames[s.caida.relations[start+i]],
		}
		if tags := s.bgp.lookupASNTags(peer); len(tags) > 0 {
			rel.Tags = tags
		}
		out = append(out, rel)
	}
	return out
}

// EstimateASPath computes a shortest AS hop path merging observed traceroute edges and CAIDA relationships.
func (m *Manager) EstimateASPath(srcASN, dstASN uint32, observedAdj map[uint32][]uint32) (int, []uint32, bool) {
	if m == nil {
		return 0, nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := m.snap.Load()
	if s == nil {
		return 0, nil, false
	}
	return s.caida.estimatePath(srcASN, dstASN, observedAdj)
}
