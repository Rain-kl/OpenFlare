// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package computepackage handles the portable OpenFlare function deployment format.
package computepackage

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"unicode"
)

const (
	manifestName = "openflare.json"
	defaultEntry = "handler.wasm"
	// RuntimeWASIHTTP identifies a WASI HTTP Component deployment.
	RuntimeWASIHTTP   = "wasi-http@0.2"
	schemaVersion     = 1
	maxManifestBytes  = 16 << 10
	maxComponentBytes = 8 << 20
	// MaxPackageBytes bounds a deployment ZIP before parsing or storage.
	MaxPackageBytes = 8 << 20
)

var componentHeader = []byte("\x00asm\x0d\x00\x01\x00")

// Manifest identifies the runtime and the exact file required by the deployment.
type Manifest struct {
	SchemaVersion int                 `json:"schema_version"`
	Runtime       string              `json:"runtime"`
	Entry         string              `json:"entry"`
	Files         map[string]FileInfo `json:"files"`
}

// FileInfo records the uncompressed file length and SHA-256.
type FileInfo struct {
	Size   uint64 `json:"size"`
	SHA256 string `json:"sha256"`
}

// Build wraps one compiled Wasm Component in a deployment ZIP.
func Build(dst io.Writer, component io.Reader) (Manifest, error) {
	data, err := io.ReadAll(io.LimitReader(component, maxComponentBytes+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("read Wasm component: %w", err)
	}
	if len(data) > maxComponentBytes || !bytes.HasPrefix(data, componentHeader) {
		return Manifest{}, errors.New("expected a Wasm Component no larger than 8 MiB")
	}
	sum := sha256.Sum256(data)
	manifest := Manifest{
		SchemaVersion: schemaVersion,
		Runtime:       RuntimeWASIHTTP,
		Entry:         defaultEntry,
		Files:         map[string]FileInfo{defaultEntry: {Size: uint64(len(data)), SHA256: hex.EncodeToString(sum[:])}},
	}
	archive := zip.NewWriter(&archiveWriter{dst: dst, remaining: MaxPackageBytes})
	err = writeMembers(archive, manifest, data)
	if closeErr := archive.Close(); err != nil || closeErr != nil {
		return Manifest{}, errors.Join(err, closeErr)
	}
	return manifest, nil
}

type archiveWriter struct {
	dst       io.Writer
	remaining int
}

func (writer *archiveWriter) Write(data []byte) (int, error) {
	if len(data) > writer.remaining {
		return 0, errors.New("deployment ZIP exceeds 8 MiB")
	}
	size, err := writer.dst.Write(data)
	writer.remaining -= size
	return size, err
}

func writeMembers(archive *zip.Writer, manifest Manifest, data []byte) error {
	member, err := archive.Create(manifestName)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(member).Encode(manifest); err != nil {
		return err
	}
	member, err = archive.Create(manifest.Entry)
	if err != nil {
		return err
	}
	_, err = member.Write(data)
	return err
}

// Inspect checks the container, manifest, size and content digest without extracting files.
// Linking against the selected WASI HTTP host remains an execution-readiness check.
func Inspect(src io.ReaderAt, size int64) (Manifest, error) {
	if size <= 0 || size > MaxPackageBytes {
		return Manifest{}, errors.New("deployment ZIP must be between 1 byte and 8 MiB")
	}
	archive, err := zip.NewReader(src, size)
	if err != nil {
		return Manifest{}, fmt.Errorf("read deployment ZIP: %w", err)
	}
	manifestFile, component, err := findMembers(archive.File)
	if err != nil {
		return Manifest{}, err
	}
	manifest, err := readManifest(manifestFile)
	if err != nil {
		return Manifest{}, err
	}
	entry, present := manifest.Files[component.Name]
	if manifest.SchemaVersion != schemaVersion || manifest.Runtime != RuntimeWASIHTTP ||
		manifest.Entry != component.Name || len(manifest.Files) != 1 || !present {
		return Manifest{}, errors.New("manifest does not describe the WASI HTTP Component")
	}
	if err := verifyComponent(component, entry); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func findMembers(files []*zip.File) (*zip.File, *zip.File, error) {
	const requiredMembers = 2
	if len(files) != requiredMembers {
		return nil, nil, errors.New("deployment ZIP must contain a manifest and one Wasm Component")
	}
	var manifestFile, component *zip.File
	for _, file := range files {
		if !file.Mode().IsRegular() || (file.Method != zip.Store && file.Method != zip.Deflate) {
			return nil, nil, errors.New("deployment ZIP contains a non-regular or unsupported member")
		}
		switch {
		case file.Name == manifestName && manifestFile == nil:
			manifestFile = file
		case validEntry(file.Name) && component == nil:
			component = file
		default:
			return nil, nil, errors.New("deployment ZIP contains an invalid or duplicate member name")
		}
	}
	if manifestFile == nil || component == nil {
		return nil, nil, errors.New("deployment ZIP is missing its manifest or Wasm Component")
	}
	return manifestFile, component, nil
}

func validEntry(name string) bool {
	const maxNameBytes = 128
	return len(name) <= maxNameBytes && fs.ValidPath(name) &&
		!strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) == -1 &&
		strings.HasSuffix(name, ".wasm")
}

func readManifest(file *zip.File) (Manifest, error) {
	if file.UncompressedSize64 > maxManifestBytes {
		return Manifest{}, errors.New("openflare.json exceeds 16 KiB")
	}
	src, err := file.Open()
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = src.Close() }()
	data, err := io.ReadAll(io.LimitReader(src, maxManifestBytes+1))
	if err != nil {
		return Manifest{}, err
	}
	if len(data) > maxManifestBytes {
		return Manifest{}, errors.New("openflare.json exceeds 16 KiB")
	}
	if err := checkJSONNames(json.NewDecoder(bytes.NewReader(data)), 0); err != nil {
		return Manifest{}, fmt.Errorf("read openflare.json: %w", err)
	}
	var manifest Manifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("read openflare.json: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Manifest{}, errors.New("unexpected data after openflare.json")
	}
	return manifest, nil
}

func checkJSONNames(decoder *json.Decoder, depth int) error {
	const maxDepth = 4
	if depth > maxDepth {
		return errors.New("manifest nesting exceeds schema depth")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token == json.Delim('[') {
		return errors.New("manifest arrays are not supported")
	}
	if token != json.Delim('{') {
		return nil
	}
	seen := make(map[string]struct{})
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		name, ok := token.(string)
		if !ok {
			return errors.New("invalid manifest field")
		}
		// The Go JSON decoder matches struct fields case-insensitively.
		key := strings.ToLower(name)
		if _, duplicate := seen[key]; duplicate {
			return errors.New("duplicate manifest field")
		}
		seen[key] = struct{}{}
		if err := checkJSONNames(decoder, depth+1); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}

func verifyComponent(file *zip.File, entry FileInfo) error {
	if entry.Size < uint64(len(componentHeader)) || entry.Size > maxComponentBytes ||
		entry.Size != file.UncompressedSize64 {
		return errors.New("manifest and Wasm Component sizes do not match")
	}
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	header := make([]byte, len(componentHeader))
	if _, err := io.ReadFull(src, header); err != nil || !bytes.Equal(header, componentHeader) {
		return errors.New("deployment member is not a Wasm Component")
	}
	digest := sha256.New()
	_, _ = digest.Write(header)
	remaining := int64(entry.Size) - int64(len(header))
	actual, err := io.Copy(digest, io.LimitReader(src, remaining+1))
	if err != nil {
		return fmt.Errorf("read Wasm Component: %w", err)
	}
	if actual != remaining || hex.EncodeToString(digest.Sum(nil)) != entry.SHA256 {
		return errors.New("component size or SHA-256 does not match its manifest")
	}
	return nil
}
