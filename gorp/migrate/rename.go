// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package migrate

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
)

// Rename returns the migration chain of a table whose entry type was named from and is
// now named to. migrations are the chain that the table ran under the name from. The
// first migration, identified by migrationKey, moves every entry from the old key
// prefix to the new one and keeps each key and value. Each migration of migrations
// then runs only when the table did not run it under the name from. The last migration
// deletes the record of the migrations that ran under the name from. Rename moves only
// entries in the current key format. The name of no other table's entry type may start
// with from.
func Rename(
	migrationKey, from, to string,
	migrations ...gorp.Migration,
) []gorp.Migration {
	chain := make([]gorp.Migration, 0, len(migrations)+2)
	chain = append(chain, New(
		migrationKey,
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return movePrefix(ctx, tx, key.NamedPrefix(from), key.NamedPrefix(to))
		},
	))
	for _, m := range migrations {
		chain = append(chain, gorp.MovedMigration(from, m))
	}
	return append(chain, New(
		migrationKey+"_record",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return tx.Delete(ctx, key.Migrations(from))
		},
	))
}

// movePrefix rewrites every entry whose key starts with from so that its key starts
// with to instead.
func movePrefix(ctx context.Context, tx gorp.Tx, from, to []byte) (err error) {
	itr, err := tx.OpenIterator(kv.IterPrefix(from))
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, itr.Close()) }()
	for itr.First(); itr.Valid(); itr.Next() {
		old := itr.Key()
		next := append(append([]byte{}, to...), old[len(from):]...)
		if err = tx.Set(ctx, next, append([]byte{}, itr.Value()...)); err != nil {
			return err
		}
		if err = tx.Delete(ctx, old); err != nil {
			return err
		}
	}
	return nil
}
