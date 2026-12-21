// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

type mmdbGeoRecord struct {
	Continent struct {
		Code string `maxminddb:"code"`
	} `maxminddb:"continent"`
	Country struct {
		ISOCode string            `maxminddb:"iso_code"`
		Names   map[string]string `maxminddb:"names"`
	} `maxminddb:"country"`
	RegisteredCountry struct {
		ISOCode string            `maxminddb:"iso_code"`
		Names   map[string]string `maxminddb:"names"`
	} `maxminddb:"registered_country"`
	Subdivisions []struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"subdivisions"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
	Location struct {
		Latitude       float64 `maxminddb:"latitude"`
		Longitude      float64 `maxminddb:"longitude"`
		AccuracyRadius uint16  `maxminddb:"accuracy_radius"`
	} `maxminddb:"location"`
	Traits struct {
		IsAnycast bool `maxminddb:"is_anycast"`
	} `maxminddb:"traits"`
	CountryCode string `maxminddb:"country_code"`
}

type geoLookupFields struct {
	continentCode    string
	countryISO       string
	countryName      string
	regionCode       string
	cityName         string
	latitude         *float64
	longitude        *float64
	accuracyRadiusKm float64
	geoSource        string
	isAnycast        bool
}

type mmdbASNRecord struct {
	AutonomousSystemNumber       uint32 `maxminddb:"autonomous_system_number"`
	AutonomousSystemOrganization string `maxminddb:"autonomous_system_organization"`
	ASN                          uint32 `maxminddb:"asn"`
	ASName                       string `maxminddb:"as_name"`
}

type mmdbHandle struct {
	reader *maxminddb.Reader
	refs   atomic.Int32
	closed atomic.Bool
}

func newMMDBHandle(reader *maxminddb.Reader) *mmdbHandle {
	if reader == nil {
		return nil
	}
	h := &mmdbHandle{reader: reader}
	h.refs.Store(1)
	return h
}

func (h *mmdbHandle) retain() *mmdbHandle {
	if h == nil {
		return nil
	}
	h.refs.Add(1)
	return h
}

func (h *mmdbHandle) release() {
	if h == nil {
		return
	}
	if h.refs.Add(-1) == 0 && h.closed.CompareAndSwap(false, true) && h.reader != nil {
		_ = h.reader.Close()
	}
}

type mmdbBundle struct {
	country *mmdbHandle
	city    *mmdbHandle
	asn     *mmdbHandle
}

func (b *mmdbBundle) hasLoaded() bool {
	return b != nil && (b.country != nil || b.city != nil || b.asn != nil)
}

func (b *mmdbBundle) release() {
	if b == nil {
		return
	}
	b.country.release()
	b.city.release()
	b.asn.release()
}

type mmdbLoadResult struct {
	bundle        *mmdbBundle
	statuses      []DatasetFileStatus
	countryFP     datasetFileFingerprint
	cityFP        datasetFileFingerprint
	asnFP         datasetFileFingerprint
	countryReused bool
	cityReused    bool
	asnReused     bool
}

func (r *mmdbLoadResult) allReused() bool {
	return r.countryReused && r.cityReused && r.asnReused
}

func (r *mmdbLoadResult) retainReused() {
	if r.countryReused && r.bundle.country != nil {
		r.bundle.country.retain()
	}
	if r.cityReused && r.bundle.city != nil {
		r.bundle.city.retain()
	}
	if r.asnReused && r.bundle.asn != nil {
		r.bundle.asn.retain()
	}
}

const (
	mmdbDatasetCount    = 3
	embeddedMMDBLicense = "CC BY-SA 4.0 / MaxMind GeoLite2 EULA"
)

func loadMMDBBundleIncremental(
	dir string,
	manifest *Manifest,
	fallbackCountryFn func() []byte,
	prev *Snapshot,
) mmdbLoadResult {
	var prevCountry, prevCity, prevASN *mmdbHandle
	var prevCountryFP, prevCityFP, prevASNFP datasetFileFingerprint
	var prevCountryOK, prevCityOK, prevASNOK bool
	if prev != nil && prev.dataDir == dir && prev.mmdb != nil {
		prevCountry, prevCity, prevASN = prev.mmdb.country, prev.mmdb.city, prev.mmdb.asn
		prevCountryFP, prevCityFP, prevASNFP = prev.mmdbCountryFP, prev.mmdbCityFP, prev.mmdbASNFP
		prevCountryOK = prev.mmdbCountryFP.sizeBytes > 0 && prevCountry != nil
		prevCityOK = prev.mmdbCityFP.sizeBytes > 0 && prevCity != nil
		prevASNOK = prev.mmdbASNFP.sizeBytes > 0 && prevASN != nil
	}

	countryH, countrySt, countryFP, countryReused := openMMDBCandidateIncremental(
		dir, manifest, "geoip_country",
		[]string{"GeoLite2-Country.mmdb", "sapics-country.mmdb"},
		fallbackCountryFn, prevCountry, prevCountryFP, prevCountryOK,
	)
	cityH, citySt, cityFP, cityReused := openMMDBCandidateIncremental(
		dir, manifest, "geoip_city",
		[]string{"GeoLite2-City.mmdb"},
		nil, prevCity, prevCityFP, prevCityOK,
	)
	asnH, asnSt, asnFP, asnReused := openMMDBCandidateIncremental(
		dir, manifest, "geoip_asn",
		[]string{"GeoLite2-ASN.mmdb", "sapics-asn.mmdb"},
		nil, prevASN, prevASNFP, prevASNOK,
	)

	return mmdbLoadResult{
		bundle: &mmdbBundle{
			country: countryH,
			city:    cityH,
			asn:     asnH,
		},
		statuses:      []DatasetFileStatus{countrySt, citySt, asnSt},
		countryFP:     countryFP,
		cityFP:        cityFP,
		asnFP:         asnFP,
		countryReused: countryReused,
		cityReused:    cityReused,
		asnReused:     asnReused,
	}
}

func applyMMDBManifest(status *DatasetFileStatus, manifest *Manifest) string {
	if manifest == nil {
		return ""
	}
	entry, ok := manifest.Datasets[status.Key]
	if !ok {
		return ""
	}
	status.SourceURL = entry.SourceURL
	status.License = entry.License
	if entry.Filename != "" {
		status.Filename = entry.Filename
	}
	if entry.FetchedAtUnix > 0 {
		t := time.Unix(entry.FetchedAtUnix, 0).UTC()
		status.UpdatedAt = &t
	}
	return entry.SHA256
}

func findMMDBPathInfo(dir string, status *DatasetFileStatus, candidates []string) (string, os.FileInfo) {
	if strings.TrimSpace(dir) == "" {
		return "", nil
	}
	ordered := make([]string, 0, len(candidates)+1)
	if status.Filename != "" {
		ordered = append(ordered, status.Filename)
	}
	for _, c := range candidates {
		if c != status.Filename {
			ordered = append(ordered, c)
		}
	}
	for _, name := range ordered {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}
		status.Filename = name
		status.Path = p
		status.SizeBytes = info.Size()
		modTime := info.ModTime().UTC()
		if status.UpdatedAt == nil {
			status.UpdatedAt = &modTime
		}
		return p, info
	}
	return "", nil
}

func openMMDBCandidateIncremental(
	dir string,
	manifest *Manifest,
	key string,
	candidates []string,
	fallbackFn func() []byte,
	prevHandle *mmdbHandle,
	prevFP datasetFileFingerprint,
	prevLoaded bool,
) (*mmdbHandle, DatasetFileStatus, datasetFileFingerprint, bool) {
	status := DatasetFileStatus{
		Key:      key,
		Filename: candidates[0],
	}
	manifestSHA := applyMMDBManifest(&status, manifest)

	if chosenPath, info := findMMDBPathInfo(dir, &status, candidates); chosenPath != "" {
		fp := fingerprintFromStat(chosenPath, info, manifestSHA)
		if prevLoaded && prevHandle != nil && prevHandle.reader != nil && prevFP == fp {
			status.Loaded = true
			status.RecordCount = int(prevHandle.reader.Metadata.NodeCount) //nolint:gosec // node count fits in int on 64-bit
			return prevHandle, status, fp, true
		}
		reader, loadErr := readAndOpenMMDB(chosenPath)
		if loadErr != nil {
			status.Error = loadErr.Error()
		} else {
			status.Loaded = true
			status.RecordCount = int(reader.Metadata.NodeCount) //nolint:gosec // node count fits in int on 64-bit
			return newMMDBHandle(reader), status, fp, false
		}
	}

	if fallbackFn != nil {
		if h, fp, reused, handled := openMMDBFallback(fallbackFn, &status, candidates[0], prevHandle, prevFP, prevLoaded); handled {
			return h, status, fp, reused
		}
	}

	reusedMissing := prevHandle == nil && !prevLoaded && prevFP == (datasetFileFingerprint{})
	return nil, status, datasetFileFingerprint{}, reusedMissing
}

func openMMDBFallback(
	fallbackFn func() []byte,
	status *DatasetFileStatus,
	defaultName string,
	prevHandle *mmdbHandle,
	prevFP datasetFileFingerprint,
	prevLoaded bool,
) (*mmdbHandle, datasetFileFingerprint, bool, bool) {
	fallbackBytes := fallbackFn()
	if len(fallbackBytes) == 0 {
		return nil, datasetFileFingerprint{}, false, false
	}
	sum := sha256.Sum256(fallbackBytes)
	fbFP := datasetFileFingerprint{
		sizeBytes: int64(len(fallbackBytes)),
		sha256:    hex.EncodeToString(sum[:]),
		embedded:  true,
	}
	if prevLoaded && prevHandle != nil && prevHandle.reader != nil && prevFP == fbFP {
		populateEmbeddedMMDBStatus(status, defaultName, len(fallbackBytes), prevHandle.reader)
		return prevHandle, fbFP, true, true
	}
	reader, err := maxminddb.FromBytes(fallbackBytes)
	if err != nil {
		status.Error = err.Error()
		return nil, datasetFileFingerprint{}, false, false
	}
	populateEmbeddedMMDBStatus(status, defaultName, len(fallbackBytes), reader)
	return newMMDBHandle(reader), fbFP, false, true
}

func populateEmbeddedMMDBStatus(status *DatasetFileStatus, defaultName string, size int, reader *maxminddb.Reader) {
	status.Loaded = true
	status.Filename = "embedded:" + defaultName
	status.SizeBytes = int64(size)
	status.RecordCount = int(reader.Metadata.NodeCount) //nolint:gosec // node count fits in int on 64-bit
	status.SourceURL = "embedded-fallback"
	status.License = embeddedMMDBLicense
}

func readAndOpenMMDB(path string) (*maxminddb.Reader, error) {
	reader, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open mmdb: %w", err)
	}
	return reader, nil
}

func (b *mmdbBundle) lookupGeo(ip net.IP) geoLookupFields {
	if b == nil || ip == nil {
		return geoLookupFields{}
	}
	if b.city != nil && b.city.reader != nil {
		var rec mmdbGeoRecord
		if err := b.city.reader.Lookup(ip, &rec); err == nil {
			fields := extractGeoFields(&rec, true)
			if fields.countryISO != "" || fields.latitude != nil {
				return fields
			}
		}
	}
	if b.country != nil && b.country.reader != nil {
		var rec mmdbGeoRecord
		if err := b.country.reader.Lookup(ip, &rec); err == nil {
			return extractGeoFields(&rec, false)
		}
	}
	return geoLookupFields{}
}

func (b *mmdbBundle) lookupASN(ip net.IP) (uint32, string) {
	if b == nil || b.asn == nil || b.asn.reader == nil || ip == nil {
		return 0, ""
	}
	var rec mmdbASNRecord
	if err := b.asn.reader.Lookup(ip, &rec); err != nil {
		return 0, ""
	}
	asn := rec.AutonomousSystemNumber
	if asn == 0 {
		asn = rec.ASN
	}
	org := strings.TrimSpace(rec.AutonomousSystemOrganization)
	if org == "" {
		org = strings.TrimSpace(rec.ASName)
	}
	return asn, org
}

func extractGeoFields(rec *mmdbGeoRecord, fromCityDB bool) geoLookupFields {
	countryISO := strings.ToUpper(strings.TrimSpace(rec.Country.ISOCode))
	if countryISO == "" {
		countryISO = strings.ToUpper(strings.TrimSpace(rec.RegisteredCountry.ISOCode))
	}
	if countryISO == "" {
		countryISO = strings.ToUpper(strings.TrimSpace(rec.CountryCode))
	}
	countryName := strings.TrimSpace(rec.Country.Names["en"])
	if countryName == "" {
		countryName = strings.TrimSpace(rec.RegisteredCountry.Names["en"])
	}
	if countryName == "" {
		countryName = countryISO
	}
	regionCode := ""
	if len(rec.Subdivisions) > 0 {
		regionCode = FormatSubdivisionCode(countryISO, rec.Subdivisions[0].ISOCode)
	}
	cityName := strings.TrimSpace(rec.City.Names["en"])

	var lat, lon *float64
	if rec.Location.Latitude != 0 || rec.Location.Longitude != 0 {
		la := rec.Location.Latitude
		lo := rec.Location.Longitude
		lat = &la
		lon = &lo
	}

	geoSource := GeoSourceUnknown
	if fromCityDB && lat != nil && lon != nil {
		geoSource = GeoSourceCity
	} else if countryISO != "" {
		geoSource = GeoSourceCountry
	}

	return geoLookupFields{
		continentCode:    strings.ToUpper(strings.TrimSpace(rec.Continent.Code)),
		countryISO:       countryISO,
		countryName:      countryName,
		regionCode:       regionCode,
		cityName:         cityName,
		latitude:         lat,
		longitude:        lon,
		accuracyRadiusKm: float64(rec.Location.AccuracyRadius),
		geoSource:        geoSource,
		isAnycast:        rec.Traits.IsAnycast,
	}
}
