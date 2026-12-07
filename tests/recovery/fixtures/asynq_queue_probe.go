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

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: asynq-queue-probe enqueue|check 127.0.0.1:PORT")
		os.Exit(2)
	}
	opt := asynq.RedisClientOpt{Addr: os.Args[2]}
	switch os.Args[1] {
	case "enqueue":
		client := asynq.NewClient(opt)
		defer client.Close()
		_, err := client.Enqueue(
			asynq.NewTask("fixture:durability", []byte("local-only")),
			asynq.Queue("durability-fixture"),
			asynq.TaskID("test-queued-item"),
		)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("ENQUEUED")
	case "check":
		inspector := asynq.NewInspector(opt)
		defer inspector.Close()
		_, err := inspector.GetTaskInfo("durability-fixture", "test-queued-item")
		if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
			fmt.Println("MISSING")
			return
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("FOUND")
	default:
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(2)
	}
}
