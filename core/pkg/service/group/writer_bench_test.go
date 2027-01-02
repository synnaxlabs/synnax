// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func openBenchGroups(b *testing.B) (*gorp.DB, *group.Service) {
	b.Helper()
	ctx := context.Background()
	db := gorp.Wrap(memkv.New())
	stop := testutil.GoRun(ctx, db.Run)
	svc, err := group.OpenService(ctx, group.ServiceConfig{
		DB: db, NameRules: nameRules,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := svc.Close(); err != nil {
			b.Error(err)
		}
		if err := stop(); err != nil {
			b.Error(err)
		}
		if err := db.Close(); err != nil {
			b.Error(err)
		}
	})
	return db, svc
}

// BenchmarkWriterCreate creates one group in a transaction that it does not commit.
func BenchmarkWriterCreate(b *testing.B) {
	ctx := context.Background()
	db, svc := openBenchGroups(b)
	b.ReportAllocs()
	for b.Loop() {
		tx := db.OpenTx()
		g := group.Group{Name: "Test stand 3", Scope: resource.TypeColor}
		if err := svc.NewWriter(tx).Create(ctx, &g); err != nil {
			b.Fatal(err)
		}
		if err := tx.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkWriterRename renames one group in a transaction that it does not commit.
func BenchmarkWriterRename(b *testing.B) {
	ctx := context.Background()
	db, svc := openBenchGroups(b)
	tx := db.OpenTx()
	b.Cleanup(func() {
		if err := tx.Close(); err != nil {
			b.Error(err)
		}
	})
	g := group.Group{Name: "Test stand", Scope: resource.TypeColor}
	if err := svc.NewWriter(tx).Create(ctx, &g); err != nil {
		b.Fatal(err)
	}
	names := [2]string{"Test stand 3", "Test stand 4"}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if err := svc.NewWriter(tx).Rename(ctx, g.Key, names[i%2]); err != nil {
			b.Fatal(err)
		}
	}
}
