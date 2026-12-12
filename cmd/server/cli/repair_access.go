// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/spf13/cobra"
)

type repairFlags struct {
	file, node, batch, apply string
	offline                  bool
}

func newRepairAccessCommand() *cobra.Command {
	var flags repairFlags
	cmd := &cobra.Command{
		Use:   "repair-access-batch",
		Short: "Check one unresolved ClickHouse delivery against its private Edge snapshot",
		Args:  cobra.NoArgs,
		// No service bootstrap, telemetry, migrations, jobs or writers.
		PersistentPreRun:  func(*cobra.Command, []string) {},
		PersistentPostRun: func(*cobra.Command, []string) {},
		RunE:              func(cmd *cobra.Command, _ []string) error { return flags.run(cmd) },
	}
	cmd.Flags().StringVar(&flags.file, "snapshot", "", "Path to a private copy of access-logs.inflight.json")
	cmd.Flags().StringVar(&flags.node, "node-id", "", "Authenticated Edge node ID")
	cmd.Flags().StringVar(&flags.batch, "batch-id", "", "One unresolved batch ID")
	cmd.Flags().StringVar(&flags.apply, "apply", "", "Exact fingerprint returned by the read-only check")
	cmd.Flags().BoolVar(&flags.offline, "writers-stopped", false, "Confirm all writers and cleanup jobs are stopped, backups verified and the single native server drained")
	for _, name := range []string{"snapshot", "node-id", "batch-id"} {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}
	return cmd
}

func (f repairFlags) run(cmd *cobra.Command) error {
	const timeout = 30 * time.Second
	if f.apply != "" || f.offline {
		fingerprint, err := hex.DecodeString(f.apply)
		if !f.offline || err != nil || len(fingerprint) != sha256.Size {
			return errors.New("writing requires --writers-stopped and the exact --apply fingerprint")
		}
	}
	raw, err := readRepairSnapshot(f.file)
	if err != nil {
		return err
	}
	defer func() { clear(raw) }()
	ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()
	report, err := agent.RepairAccessBatch(ctx, f.node, f.batch, raw, f.apply)
	if err != nil {
		return safeRepairFailure(err)
	}
	mode := "Preview"
	if f.offline {
		mode = "Verified and committed"
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: requests=%d events=%d missing_requests_before=%d missing_events_before=%d fingerprint=%s\n", mode, report.Requests, report.Events, report.MissingRequests, report.MissingEvents, report.Fingerprint)
	return err
}

// Native errors may quote payload fields. Return only bounded categories.
func safeRepairFailure(err error) error {
	for _, reason := range []error{logstore.ErrMigrating, logstore.ErrDeliveryExpired, logstore.ErrDeliveryConflict, logstore.ErrDeliveryUnavailable, logstore.ErrRequestCommitUnknown, context.DeadlineExceeded} {
		if errors.Is(err, reason) {
			return reason
		}
	}
	return errors.New("access repair could not be verified; keep writers stopped and repeat the read-only check")
}

func readRepairSnapshot(path string) ([]byte, error) {
	invalid := errors.New("expected a readable, private, regular Edge snapshot within the size limit")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, invalid
	}
	file, err := os.Open(path) //nolint:gosec // private operator-supplied local file
	if err != nil {
		return nil, invalid
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > agent.MaxRepairSnapshotBytes {
		return nil, invalid
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(file, agent.MaxRepairSnapshotBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, invalid
	}
	return data, nil
}
