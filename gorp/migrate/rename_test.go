// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package migrate_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// priorEntry is the entry type of a table under its old name.
type priorEntry struct {
	ID   int32
	Data string
}

func (f priorEntry) GorpKey() int32 { return f.ID }

func (priorEntry) CustomTypeName() string { return "priorEntry" }

// movedEntry is the entry type of the same table under its new name.
type movedEntry struct {
	ID   int32
	Data string
}

func (r movedEntry) GorpKey() int32 { return r.ID }

func (movedEntry) CustomTypeName() string { return "movedEntry" }

var _ = Describe("Rename", func() {
	var (
		kvs  kv.DB
		db   *gorp.DB
		runs []string
	)
	BeforeEach(func() {
		kvs = memkv.New()
		db = DeferClose(gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec)))
		runs = nil
	})

	counted := func(key string) gorp.Migration {
		return migrate.New(
			key,
			func(context.Context, gorp.Tx, alamos.Instrumentation) error {
				runs = append(runs, key)
				return nil
			},
		)
	}

	openRenamed := func(ctx context.Context, migrations ...gorp.Migration) {
		GinkgoHelper()
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[int32, *movedEntry]{
			DB: db,
			Migrations: migrate.Rename(
				"rename", "priorEntry", "movedEntry", migrations...,
			),
		}))
		Expect(table.Close()).To(Succeed())
	}

	retrieveRenamed := func(ctx context.Context) []*movedEntry {
		GinkgoHelper()
		var res []*movedEntry
		Expect(gorp.NewRetrieve[int32, *movedEntry]().
			Entries(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	It("Should move every entry to the new name with its key and value",
		func(ctx SpecContext) {
			Expect(gorp.NewCreate[int32, *priorEntry]().
				Entries(&[]*priorEntry{{ID: 1, Data: "a"}, {ID: 2, Data: "b"}}).
				Exec(ctx, db)).To(Succeed())
			openRenamed(ctx)
			Expect(retrieveRenamed(ctx)).To(ConsistOf(
				&movedEntry{ID: 1, Data: "a"},
				&movedEntry{ID: 2, Data: "b"},
			))
			var old []*priorEntry
			Expect(gorp.NewRetrieve[int32, *priorEntry]().
				Entries(&old).
				Exec(ctx, db)).To(Succeed())
			Expect(old).To(BeEmpty())
		})

	It("Should skip the migrations that ran under the old name", func(ctx SpecContext) {
		former := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[int32, *priorEntry]{
			DB:         db,
			Migrations: []gorp.Migration{counted("first")},
		}))
		Expect(former.Close()).To(Succeed())
		Expect(runs).To(Equal([]string{"first"}))
		openRenamed(ctx, counted("first"), counted("second"))
		Expect(runs).To(Equal([]string{"first", "second"}))
		openRenamed(ctx, counted("first"), counted("second"))
		Expect(runs).To(Equal([]string{"first", "second"}))
	})

	It("Should delete the migration record of the old name", func(ctx SpecContext) {
		former := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[int32, *priorEntry]{
			DB:         db,
			Migrations: []gorp.Migration{counted("first")},
		}))
		Expect(former.Close()).To(Succeed())
		openRenamed(ctx, counted("first"))
		Expect(gorp.Applied(db, "priorEntry", "first")).To(BeFalse())
		Expect(gorp.Applied(db, "movedEntry", "first")).To(BeTrue())
	})

	It(
		"Should run every migration on a store with no old table",
		func(ctx SpecContext) {
			openRenamed(ctx, counted("first"), counted("second"))
			Expect(runs).To(Equal([]string{"first", "second"}))
			Expect(retrieveRenamed(ctx)).To(BeEmpty())
		},
	)

	It("Should keep the entries of other tables", func(ctx SpecContext) {
		Expect(gorp.NewCreate[int32, *entryV1]().
			Entry(&entryV1{ID: 1, Data: "kept"}).
			Exec(ctx, db)).To(Succeed())
		openRenamed(ctx)
		var res *entryV1
		Expect(gorp.NewRetrieve[int32, *entryV1]().
			Where(gorp.MatchKeys[int32, *entryV1](1)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(res.Data).To(Equal("kept"))
	})
})
