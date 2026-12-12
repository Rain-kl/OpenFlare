// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Command risk-replay computes an offline count baseline from a compact
// append-only export. It never opens an OpenFlare database or a network client.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/riskreplay"
)

type position struct {
	Rows   int    `json:"rows"`
	Digest string `json:"sha256"`
}

type input struct {
	Plan     riskreplay.Plan   `json:"plan"`
	Facts    []riskreplay.Fact `json:"facts"`
	Previous *position         `json:"previous,omitempty"`
	Study    *riskreplay.Study `json:"study,omitempty"`
}

type output struct {
	Cursor     position               `json:"cursor"`
	Report     riskreplay.Report      `json:"baseline"`
	Reviewed   *riskreplay.Evaluation `json:"reviewed_sample,omitempty"`
	Budget     int                    `json:"review_budget,omitempty"`
	Horizon    int64                  `json:"horizon_us,omitempty"`
	ReviewedAt int64                  `json:"reviewed_at_us,omitempty"`
}

func checkpoint(deployment string, rows []riskreplay.Fact) (position, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode(deployment); err != nil {
		return position{}, err
	}
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			return position{}, err
		}
	}
	return position{Rows: len(rows), Digest: hex.EncodeToString(h.Sum(nil))}, nil
}

func run(src io.Reader) (output, error) {
	const maxSnapshot = 64 << 20
	limited := &io.LimitedReader{R: src, N: maxSnapshot + 1}
	d := json.NewDecoder(limited)
	d.DisallowUnknownFields()
	var in input
	if err := d.Decode(&in); err != nil || d.Decode(new(any)) != io.EOF || limited.N <= 0 {
		return output{}, errors.New("expected one compact JSON snapshot of at most 64 MiB")
	}
	if prev := in.Previous; prev != nil {
		if prev.Rows < 0 || prev.Rows > len(in.Facts) {
			return output{}, errors.New("missing input prefix")
		}
		prefix, err := checkpoint(in.Plan.Deployment, in.Facts[:prev.Rows])
		if err != nil || prefix != *prev {
			return output{}, errors.New("input prefix changed")
		}
	}
	report, err := riskreplay.Build(in.Plan, in.Facts)
	if err != nil {
		return output{}, err
	}
	cursor, err := checkpoint(in.Plan.Deployment, in.Facts)
	if err != nil {
		return output{}, err
	}
	out := output{Cursor: cursor, Report: report}
	if in.Study != nil {
		metrics, err := report.Evaluate(*in.Study)
		if err != nil {
			return output{}, err
		}
		out.Reviewed = &metrics
		out.Horizon, out.Budget, out.ReviewedAt = in.Study.Horizon, in.Study.ReviewBudget, in.Study.ReviewedAt
	}
	return out, nil
}

func save(root *os.Root, name string, result output) error {
	const privateMode = 0o600
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateMode)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(f).Encode(result), f.Sync(), f.Close())
}

func execute() error {
	const argsWithOutputPath = 2
	if len(os.Args) != argsWithOutputPath {
		return errors.New("usage: risk-replay result.json < snapshot.json")
	}
	result, err := run(os.Stdin)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	return errors.Join(save(root, os.Args[1], result), root.Close())
}
func main() {
	if err := execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
