// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Small real-Asynq probe for disposable Valkey persistence tests.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/hibiken/asynq"
)

const (
	argumentCount = 3
	usageExitCode = 2
)

func main() {
	if len(os.Args) != argumentCount {
		fmt.Fprintln(os.Stderr, "usage: asynq-queue-probe enqueue|check 127.0.0.1:PORT")
		os.Exit(usageExitCode)
	}
	if os.Args[1] != "enqueue" && os.Args[1] != "check" {
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(usageExitCode)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(command, address string) (err error) {
	opt := asynq.RedisClientOpt{Addr: address}
	switch command {
	case "enqueue":
		client := asynq.NewClient(opt)
		defer func() { err = errors.Join(err, client.Close()) }()
		_, err = client.Enqueue(
			asynq.NewTask("fixture:durability", []byte("local-only")),
			asynq.Queue("durability-fixture"),
			asynq.TaskID("test-queued-item"),
		)
		if err != nil {
			return err
		}
		fmt.Println("ENQUEUED")
	case "check":
		inspector := asynq.NewInspector(opt)
		defer func() { err = errors.Join(err, inspector.Close()) }()
		_, err = inspector.GetTaskInfo("durability-fixture", "test-queued-item")
		if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
			fmt.Println("MISSING")
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Println("FOUND")
	}
	return nil
}
