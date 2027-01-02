// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"encoding/json"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migrations", func() {
	var db *gorp.DB
	BeforeEach(func() { db = DeferClose(gorp.Wrap(memkv.New())) })
	store := func(ctx SpecContext, channels ...v2.Channel) {
		GinkgoHelper()
		Expect(gorp.WrapWriter[v2.Key, *v2.Channel](db).
			Set(ctx, lo.ToSlicePtr(channels)...)).To(Succeed())
	}
	migrate := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              db,
			Namespace:       "channel",
			Migrations: []gorp.Migration{
				v3.StageIndexFacts, v3.Migration, v3.NameMigration,
			},
		})).To(Succeed())
	}
	// staged returns the fact that the migrations staged for key.
	staged := func(key channel.Key) v3.StagedIndexFact {
		GinkgoHelper()
		blob, closer := MustSucceed2(
			db.Get([]byte(v3.IndexFactKVPrefix + key.String())),
		)
		var fact v3.StagedIndexFact
		Expect(json.Unmarshal(blob, &fact)).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		return fact
	}

	It("Should keep their keys, which the applied set holds forever", func() {
		Expect(v3.StageIndexFacts.Key()).To(Equal("v63_stage_index_facts"))
		Expect(v3.Migration.Key()).To(Equal("v63_store_whole_key"))
		Expect(v3.NameMigration.Key()).To(Equal("v63_channel_names"))
	})

	It("Should store each key whole, under the key that the record had", func(
		ctx SpecContext,
	) {
		g := uuid.New()
		store(ctx, v2.Channel{
			Name:        "ai_0",
			Leaseholder: 1,
			LocalKey:    2,
			LocalIndex:  1,
			DataType:    telem.Float32T,
			Group:       &g,
			Description: "of the tank",
		}, v2.Channel{
			Name:        "doubled",
			Leaseholder: node.KeyFree,
			LocalKey:    3,
			DataType:    telem.Float64T,
			Virtual:     true,
			Concurrency: control.ConcurrencyShared,
		}, v2.Channel{
			// A key that another node of an old cluster leased keeps its number.
			Name: "remote", Leaseholder: 2, LocalKey: 5, DataType: telem.Uint8T,
		})
		migrate(ctx)
		var migrated []v3.Channel
		Expect(gorp.BindValues(gorp.NewRetrieve[v3.Key, *v3.Channel](), &migrated).
			Exec(ctx, db)).To(Succeed())
		Expect(migrated).To(ConsistOf(
			v3.Channel{
				RawKey:      1<<20 | 2,
				Handle:      "ai_0",
				DataType:    telem.Float32T,
				Group:       &g,
				Description: "of the tank",
			},
			v3.Channel{
				RawKey:   channel.NewKey(node.KeyFree, 3),
				Handle:   "doubled",
				DataType: telem.Float64T,
				Virtual:  true,
			},
			v3.Channel{RawKey: 2<<20 | 5, Handle: "remote", DataType: telem.Uint8T},
		))
		for _, ch := range migrated {
			Expect(gorp.NewRetrieve[v3.Key, *v3.Channel]().
				Where(gorp.MatchKeys[v3.Key, *v3.Channel](ch.RawKey)).
				Exists(ctx, db)).To(BeTrue())
		}
	})

	It("Should stage the index of each channel that is one or has one", func(
		ctx SpecContext,
	) {
		index := channel.NewKey(1, 1)
		store(
			ctx,
			v2.Channel{
				Name: "daq_time", Leaseholder: 1, LocalKey: 1, LocalIndex: 1,
				DataType: telem.TimestampT, IsIndex: true,
			},
			v2.Channel{
				Name: "ai_0", Leaseholder: 1, LocalKey: 2, LocalIndex: 1,
				DataType: telem.Float32T,
			},
			// A v0.62 Core stored the index of some virtual index channels as 0.
			v2.Channel{
				Name: "calc_time", Leaseholder: node.KeyFree, LocalKey: 3,
				DataType: telem.TimestampT, IsIndex: true, Virtual: true,
			},
		)
		migrate(ctx)
		Expect(staged(index)).
			To(Equal(v3.StagedIndexFact{Index: index, IsIndex: true}))
		Expect(staged(channel.NewKey(1, 2))).To(Equal(v3.StagedIndexFact{Index: index}))
		calcTime := channel.NewKey(node.KeyFree, 3)
		Expect(staged(calcTime)).
			To(Equal(v3.StagedIndexFact{Index: calcTime, IsIndex: true}))
	})

	DescribeTable("Should stage nothing for a channel that no index times", func(
		ctx SpecContext,
		localIndex channel.LocalKey,
	) {
		ch := v2.Channel{
			Name:        "ai_1",
			Leaseholder: 1,
			LocalKey:    4,
			LocalIndex:  localIndex,
			DataType:    telem.Float32T,
		}
		store(ctx, ch)
		migrate(ctx)
		Expect(db.Get([]byte(v3.IndexFactKVPrefix + ch.Key().String()))).Error().
			To(MatchError(query.ErrNotFound))
	},
		Entry("none", channel.LocalKey(0)),
		Entry("an index with no record", channel.LocalKey(99)),
	)

	Describe("NameMigration", func() {
		// migrated returns the channel with key 1 after an upgrade of an old channel
		// whose name from became the handle tank for reason.
		migrated := func(
			ctx SpecContext,
			from string,
			reason v1.Reason,
		) v3.Channel {
			GinkgoHelper()
			store(ctx, v2.Channel{
				Name: "tank", LocalKey: 1, Leaseholder: 1, DataType: telem.Float32T,
			})
			key := channel.NewKey(1, 1)
			Expect(v1.StageRename(
				ctx, db, resource.ID{Type: resource.TypeChannel, Key: key.String()},
				from, reason,
			)).To(Succeed())
			migrate(ctx)
			var ch *v3.Channel
			Expect(gorp.NewRetrieve[v3.Key, *v3.Channel]().
				Where(gorp.MatchKeys[v3.Key, *v3.Channel](key)).
				Entry(&ch).Exec(ctx, db)).To(Succeed())
			return *ch
		}

		DescribeTable("Should keep an old name that was no handle",
			func(ctx SpecContext, from, name string) {
				ch := migrated(ctx, from, v1.ReasonFormat)
				Expect(ch.Handle).To(Equal("tank"))
				Expect(ch.Name).To(Equal(name))
			},
			Entry("with a space", "Tank (psi)", "Tank (psi)"),
			Entry("with an invalid byte", "Tank\xff", "Tank\uFFFD"),
			Entry(
				"longer than a name can be",
				strings.Repeat("é", 1025),
				strings.Repeat("é", 1024),
			),
		)

		It("Should leave the name empty when the old name was a handle", func(
			ctx SpecContext,
		) {
			ch := migrated(ctx, "tank_pressure", v1.ReasonRepeat)
			Expect(ch.Handle).To(Equal("tank"))
			Expect(ch.Name).To(BeEmpty())
		})
	})
})
