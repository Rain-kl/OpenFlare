// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const childDialect = "OPENFLARE_CAPACITY_REVISION_TEST_DIALECT"
const childArg = "OPENFLARE_CAPACITY_REVISION_TEST_PRIVATE_DB"

func TestCapacityRevisionChild(t *testing.T) {
	driver, arg := os.Getenv(childDialect), os.Getenv(childArg)
	if driver == "" {
		t.Skip("invoked as a child by the dedicated local database fixture")
	}
	var connector gorm.Dialector
	switch driver {
	case "sqlite":
		require.True(t, filepath.IsAbs(arg))
		connector = sqlite.Open(arg + "?_pragma=busy_timeout%285000%29")
	case "postgres":
		// Never consult an application DSN or access a non-loopback server.
		require.True(t, strings.HasPrefix(arg, "host=127.0.0.1 port="))
		connector = postgres.Open(arg)
	default:
		t.Fatal("unexpected private fixture dialect")
	}
	conn, e := gorm.Open(connector, &gorm.Config{})
	require.NoError(t, e)
	sq, e := conn.DB()
	require.NoError(t, e)
	sq.SetMaxOpenConns(1)
	defer sq.Close()
	db.SetDB(conn)
	defer db.SetDB(nil)
	for i := 0; i < 6; i++ {
		n, e := logstore.ReserveCapacityRevision(context.Background(), 0)
		require.NoError(t, e)
		fmt.Printf("CAPACITY_TICKET=%d\n", n)
	}
}

func TestCapacityRevisionProcesses(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := context.Background()
		var arg string
		switch dialect {
		case "sqlite":
			var entries []struct{ Name, File string }
			require.NoError(t, conn.Raw("PRAGMA database_list").Scan(&entries).Error)
			for _, row := range entries {
				if row.Name == "main" {
					arg = row.File
					break
				}
			}
			require.True(t, filepath.IsAbs(arg))
			require.Equal(t, "test.sqlite", filepath.Base(arg))
		case "postgres":
			var addr, username, schema, dbname string
			var port int
			require.NoError(t, conn.Raw("select host(inet_server_addr()),inet_server_port(),current_user,current_schema(),current_database()").Row().Scan(&addr, &port, &username, &schema, &dbname))
			if addr != "127.0.0.1" {
				t.Skip("cross-process probe requires an explicit local-only PostgreSQL fixture")
			}
			ident := regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
			require.True(t, ident.MatchString(username) && ident.MatchString(dbname))
			require.Regexp(t, `^testdb_[0-9]+$`, schema)
			arg = fmt.Sprintf("host=127.0.0.1 port=%d user=%s dbname=%s search_path=%s sslmode=disable", port, username, dbname, schema)
		default:
			t.Fatal(dialect)
		}
		type outcome struct {
			out []byte
			err error
		}
		results := make(chan outcome, 3)
		for i := 0; i < 3; i++ {
			go func() {
				c := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCapacityRevisionChild$")
				c.Env = []string{"TZ=UTC", "GOMAXPROCS=1", "PGPASSWORD=" + os.Getenv("PGPASSWORD"), childDialect + "=" + dialect, childArg + "=" + arg}
				b, e := c.CombinedOutput()
				results <- outcome{b, e}
			}()
		}
		var tickets []int
		pat := regexp.MustCompile(`(?m)^CAPACITY_TICKET=([0-9]+)$`)
		for i := 0; i < 3; i++ {
			r := <-results
			require.NoError(t, r.err, string(r.out))
			for _, m := range pat.FindAllSubmatch(r.out, -1) {
				n, e := strconv.Atoi(string(m[1]))
				require.NoError(t, e)
				tickets = append(tickets, n)
			}
		}
		sort.Ints(tickets)
		require.Len(t, tickets, 18)
		for i, n := range tickets {
			require.Equal(t, i+2, n)
		}
		next, e := logstore.ReserveCapacityRevision(ctx, 100)
		require.NoError(t, e)
		require.Equal(t, int64(101), next)
		// Never expose a revision from a transaction that could still roll back.
		require.NoError(t, db.WithinTx(ctx, func(tx context.Context) error {
			_, e := logstore.ReserveCapacityRevision(tx, 0)
			require.ErrorContains(t, e, "before entering")
			return nil
		}))
		_, e = logstore.ReserveCapacityRevision(ctx, math.MaxInt64)
		require.Error(t, e)
	})
}
