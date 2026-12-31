// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv2 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("CalculationTextMigration", func() {
	const host node.Key = 1
	var (
		db    *gorp.DB
		first = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	)
	BeforeEach(func() { db = DeferClose(gorp.Wrap(memkv.New())) })
	channel := func(local v1.LocalKey, name string, folder *uuid.UUID) v1.Channel {
		return v1.Channel{
			Name:        name,
			Leaseholder: node.KeyFree,
			LocalKey:    local,
			LocalIndex:  local,
			IsIndex:     true,
			Virtual:     true,
			Group:       folder,
		}
	}
	folder := func(key uuid.UUID, name string) groupv2.Group {
		return groupv2.Group{Key: key, Name: name, Scope: resource.TypeChannel}
	}
	// migrate stores channels and folders, and runs the handle and text passes.
	migrate := func(
		ctx context.Context,
		channels []v1.Channel,
		folders ...groupv2.Group,
	) {
		GinkgoHelper()
		Expect(gorp.WrapWriter[v1.Key, *v1.Channel](db).
			Set(ctx, lo.ToSlicePtr(channels)...)).To(Succeed())
		Expect(gorp.WrapWriter[groupv2.Key, *groupv2.Group](db).
			Set(ctx, lo.ToSlicePtr(folders)...)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: "channel",
			Migrations: []gorp.Migration{
				v1.HandleMigration,
				v1.NewFolderHandleMigration(host),
				v1.CalculationTextMigration,
			},
		})).To(Succeed())
	}
	retrieve := func(ctx context.Context, local v1.LocalKey) (c v1.Channel) {
		GinkgoHelper()
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.Channel]().
			Where(gorp.MatchKeys[v1.Key, *v1.Channel](channel(local, "", nil).Key())),
			&c).
			Exec(ctx, db)).To(Succeed())
		return c
	}
	calculation := func(local v1.LocalKey, expression string) v1.Channel {
		c := channel(local, "doubled", nil)
		c.Expression = expression
		return c
	}

	It("Should write the new handle of a channel into a calculation",
		func(ctx SpecContext) {
			migrate(ctx, []v1.Channel{
				channel(1, "metrics", nil),
				calculation(2, "// metrics\nreturn metrics * 2"),
			})
			Expect(retrieve(ctx, 2).Expression).
				To(Equal("// metrics\nreturn metrics_2 * 2"))
			Expect(v1.StagedTextSites(db)).To(BeEmpty())
		})

	It("Should leave a calculation that a v0.62 Core could not parse, and stage it",
		func(ctx SpecContext) {
			// A v0.62 Core wrapped the expression in braces, so the comment hides the
			// closing one.
			calc := calculation(2, "return metrics * 2 // metrics")
			migrate(ctx, []v1.Channel{channel(1, "metrics", nil), calc})
			Expect(retrieve(ctx, 2).Expression).To(Equal(calc.Expression))
			Expect(v1.StagedTextSites(db)).To(ConsistOf(v1.TextSite{
				Holder:  calc.ResourceID(),
				Name:    "metrics",
				NewName: "metrics_2",
				Line:    1,
				Column:  7,
			}))
		})

	It("Should write the new handle of a channel in a folder, whose path a later pass "+
		"writes", func(ctx SpecContext) {
		// "pt" reads the user's channel, the higher key, and the built-in of the name
		// in
		// its folder takes the name from it.
		builtin := channel(1, "pt", &first)
		builtin.Internal = true
		migrate(
			ctx,
			[]v1.Channel{
				builtin,
				channel(2, "pt", &first),
				calculation(3, "return pt * 2"),
			},
			folder(first, "Stand A"),
		)
		Expect(retrieve(ctx, 2).Name).To(Equal("pt_2"))
		Expect(retrieve(ctx, 3).Expression).To(Equal("return pt_2 * 2"))
		Expect(v1.StagedTextSites(db)).To(BeEmpty())
	})

	It("Should leave a name that a channel still holds", func(ctx SpecContext) {
		migrate(ctx, []v1.Channel{
			channel(1, "pt", nil),
			channel(2, "pt", nil),
			calculation(3, "return pt * 2"),
		})
		Expect(retrieve(ctx, 1).Name).To(Equal("pt_2"))
		Expect(retrieve(ctx, 3).Expression).To(Equal("return pt * 2"))
	})

	It("Should write the new handle of the channel with the highest key when a "+
		"channel in another folder keeps the old name", func(ctx SpecContext) {
		// "metrics" reads the higher key, the top-level channel.
		migrate(
			ctx,
			[]v1.Channel{
				channel(1, "metrics", &first),
				channel(2, "metrics", nil),
				calculation(3, "return metrics * 2"),
			},
			folder(first, "Plant"),
		)
		Expect(retrieve(ctx, 3).Expression).To(Equal("return metrics_2 * 2"))
	})
})

var _ = Describe("TextRename", func() {
	var db *gorp.DB
	BeforeEach(func() { db = DeferClose(gorp.Wrap(memkv.New())) })
	id := func(key v1.Key) resource.ID {
		return resource.ID{Type: resource.TypeChannel, Key: key.String()}
	}
	named := func(names map[v1.Key]string) map[v1.Key]v1.TextChannel {
		channels := make(map[v1.Key]v1.TextChannel, len(names))
		for k, n := range names {
			channels[k] = v1.TextChannel{Name: n, DataType: telem.Float32T}
		}
		return channels
	}
	stage := func(ctx SpecContext, renames ...v1.StagedRename) {
		GinkgoHelper()
		for _, r := range renames {
			Expect(v1.StageRename(ctx, db, r.ID, r.From, v1.ReasonRepeat)).
				To(Succeed())
		}
	}

	It("Should map a name to the renamed channel with the highest key that held it",
		func(ctx SpecContext) {
			stage(
				ctx,
				v1.StagedRename{ID: id(7), From: "Metrics"},
				v1.StagedRename{ID: id(3), From: "Metrics"},
			)
			rename := MustSucceed(v1.TextRename(
				db,
				named(map[v1.Key]string{3: "Metrics_2", 7: "Metrics_3", 9: "pt"}),
			))
			to := MustBeOK(rename.Rename("Metrics"))
			Expect(to).To(Equal("Metrics_3"))
			_, ok := rename.Rename("pt")
			Expect(ok).To(BeFalse())
		})

	It("Should map no name when the channel with the highest key keeps it", func(
		ctx SpecContext,
	) {
		stage(ctx, v1.StagedRename{ID: id(3), From: "Metrics"})
		Expect(v1.TextRename(
			db,
			named(map[v1.Key]string{3: "Metrics_2", 7: "Metrics"}),
		)).To(BeNil())
	})

	It("Should map a name by the bytes that each channel held before the upgrade",
		func(ctx SpecContext) {
			// v0.62 bound the NFD form to the channel that held it, which the upgrade
			// renamed. The NFC form reads the channel that keeps it, in quotes.
			stage(ctx, v1.StagedRename{ID: id(3), From: "cafe\u0301"})
			rename := MustSucceed(v1.TextRename(
				db,
				named(map[v1.Key]string{3: "cafe", 7: "café"}),
			))
			to := MustBeOK(rename.Rename("cafe\u0301"))
			Expect(to).To(Equal("cafe"))
			to = MustBeOK(rename.Rename("café"))
			Expect(to).To(Equal("café"))
		})

	It("Should map no name that only a folder held", func(ctx SpecContext) {
		stage(ctx, v1.StagedRename{
			ID:   resource.ID{Type: resource.TypeGroup, Key: uuid.New().String()},
			From: "Rigs",
		})
		Expect(v1.TextRename(db, named(map[v1.Key]string{3: "pt"}))).To(BeNil())
	})

	It("Should find a channel by key", func(ctx SpecContext) {
		stage(ctx, v1.StagedRename{ID: id(3), From: "pt"})
		rename := MustSucceed(v1.TextRename(db, named(map[v1.Key]string{3: "pt_2"})))
		Expect(rename.ResolveKey(ctx, 3)).To(And(
			HaveField("Name", "pt_2"),
			HaveField("ID", 3),
		))
		Expect(rename.ResolveKey(ctx, 4)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should return no rename when the upgrade staged none", func() {
		Expect(v1.TextRename(db, named(map[v1.Key]string{3: "pt"}))).To(BeNil())
	})

	It("Should fail on a staged rename of a channel that has no record", func(
		ctx SpecContext,
	) {
		stage(ctx, v1.StagedRename{ID: id(3), From: "pt"})
		Expect(v1.TextRename(db, named(map[v1.Key]string{}))).Error().
			To(MatchError(ContainSubstring("names no record")))
	})
})
