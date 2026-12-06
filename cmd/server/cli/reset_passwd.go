// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/user"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/spf13/cobra"
)

const (
	passwdCharset         = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%^&*"
	defaultPasswordLength = 16
)

func generateRandomPassword(length int) (string, error) {
	bytes := make([]byte, length)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	for i, b := range bytes {
		bytes[i] = passwdCharset[int(b)%len(passwdCharset)]
	}
	return string(bytes), nil
}

func newResetPasswdCommand() *cobra.Command {
	return newResetPasswdCommandWithMigrate(func() {
		migrator.Migrate()
	})
}

func newResetPasswdCommandWithMigrate(migrateFn func()) *cobra.Command {
	var usernameFlag string
	var passwordFlag string

	cmd := &cobra.Command{
		Use:   "reset-passwd",
		Short: "Reset the password for a specified account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if migrateFn != nil {
				migrateFn()
			}
			runBootstrap(bootstrap.Options{})

			username, err := resolveUsernameInput(usernameFlag, cmd.InOrStdin(), cmd.OutOrStdout())
			if err != nil {
				return err
			}

			password := passwordFlag
			if password == "" {
				password, err = generateRandomPassword(defaultPasswordLength)
				if err != nil {
					return fmt.Errorf("failed to generate random password: %w", err)
				}
			}

			updatedUser, err := user.ResetPasswordByUsername(cmd.Context(), username, password)
			if err != nil {
				return fmt.Errorf("failed to reset password for user %q: %w", username, err)
			}

			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Password reset successfully\nUsername: %s\nNew password: %s\n", updatedUser.Username, password)
			return err
		},
	}

	cmd.Flags().StringVar(&usernameFlag, "user", "", "Username of the account whose password will be reset")
	cmd.Flags().StringVar(&passwordFlag, "password", "", "New password; generated randomly if omitted")
	return cmd
}

func resolveUsernameInput(usernameFlag string, in io.Reader, out io.Writer) (string, error) {
	if username := strings.TrimSpace(usernameFlag); username != "" {
		return username, nil
	}
	if _, err := fmt.Fprint(out, "Enter username: "); err != nil {
		return "", err
	}
	reader := bufio.NewReader(in)
	input, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("failed to read username: %w", err)
	}
	username := strings.TrimSpace(input)
	if username == "" {
		return "", errors.New("username must not be empty")
	}
	return username, nil
}
