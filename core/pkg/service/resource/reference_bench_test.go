// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource_test

import (
	"strconv"
	"testing"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// openReferenceBench opens a target table that holds "t", which 50 records use and 50
// records sit under.
func openReferenceBench(b *testing.B) (*gorp.DB, *gorp.Table[string, *target]) {
	b.Helper()
	ctx := b.Context()
	db := gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec))
	stop := testutil.GoRun(ctx, db.Run)
	targets, err := gorp.OpenTable(ctx, gorp.TableConfig[string, *target]{
		DB:   db,
		Name: "target",
	})
	if err != nil {
		b.Fatal(err)
	}
	dependents, err := gorp.OpenTable(ctx, gorp.TableConfig[string, *dependent]{
		DB:   db,
		Name: "dependent",
		References: []gorp.Reference[string, *dependent]{
			gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *dependent, string]{
				Name:     "uses",
				Table:    "target",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets:  func(d *dependent) []string { return optional(d.Uses) },
			}),
			gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *dependent, string]{
				Name:     "parent",
				Table:    "target",
				OnDelete: gorp.Cascade,
				Kind:     gorp.Place,
				Targets:  func(d *dependent) []string { return optional(d.Parent) },
			}),
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := errors.Join(
			dependents.Close(), targets.Close(), stop(), db.Close(),
		); err != nil {
			b.Error(err)
		}
	})
	if err = targets.NewCreate().Entry(&target{Key: "t"}).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	held := make([]dependent, 100)
	for i := range held {
		held[i] = dependent{Key: strconv.Itoa(i), Uses: "t"}
		if i%2 == 1 {
			held[i] = dependent{Key: strconv.Itoa(i), Parent: "t"}
		}
	}
	if err = dependents.NewCreate().
		Entries(new(lo.ToSlicePtr(held))).
		Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	return db, targets
}

// BenchmarkReference measures Dependents and Uses of a target that 50 records use and
// 50 records sit under.
func BenchmarkReference(b *testing.B) {
	ctx := b.Context()
	db, targets := openReferenceBench(b)
	run := func(
		name string,
		f func() ([]resource.ID, error),
		n int,
	) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ids, err := f()
				if err != nil {
					b.Fatal(err)
				}
				if len(ids) != n {
					b.Fatalf("expected %d IDs, got %d", n, len(ids))
				}
			}
		})
	}
	run("dependents", func() ([]resource.ID, error) {
		return resource.Dependents(ctx, db, targets, "t")
	}, 100)
	run("uses", func() ([]resource.ID, error) {
		return resource.Uses(ctx, db, targets, "t")
	}, 50)
}
