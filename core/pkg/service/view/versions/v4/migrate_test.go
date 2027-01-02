// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	ranger "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v3"
	status "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should sort a stored status view by severity and keep the other views", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v3.Key, *v3.View]{DB: db}))
		var (
			labels   = []uuid.UUID{uuid.New()}
			ranges   = v3.Base{Key: uuid.New(), Name: "Ranges", Icon: new("Range")}
			statuses = v3.Base{Key: uuid.New(), Name: "Statuses", Icon: new("Status")}
			channels = v3.Base{Key: uuid.New(), Name: "Channels"}
		)
		views := []v3.View{
			{Variant: v3.RangeView{
				Base:   ranges,
				Where:  &ranger.Where{Labels: labels},
				Sort:   v3.RangeSortName,
				Layout: v3.RangeLayoutTimeline,
			}},
			{Variant: v3.StatusView{
				Base:  statuses,
				Where: &status.Where{Labels: labels},
			}},
			{Variant: v3.ChannelView{
				Base:     channels,
				Where:    &channel.Where{Calculated: new(true)},
				Grouping: v3.ChannelGroupingDevice,
			}},
		}
		Expect(gorp.NewCreate[v3.Key, *v3.View]().
			Entries(new(lo.ToSlicePtr(views))).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "View",
			Migrations: []gorp.Migration{v4.Migration},
		})).To(Succeed())
		var out []v4.View
		Expect(gorp.BindValues(gorp.NewRetrieve[v4.Key, *v4.View](), &out).
			Exec(ctx, db)).To(Succeed())
		Expect(out).To(ConsistOf(
			v4.View{Variant: v4.RangeView{
				Base:   v4.Base(ranges),
				Where:  &ranger.Where{Labels: labels},
				Sort:   v4.RangeSortName,
				Layout: v4.RangeLayoutTimeline,
			}},
			v4.View{Variant: v4.StatusView{
				Base:  v4.Base(statuses),
				Where: &status.Where{Labels: labels},
				Sort:  v4.StatusSortSeverity,
			}},
			v4.View{Variant: v4.ChannelView{
				Base:     v4.Base(channels),
				Where:    &channel.Where{Calculated: new(true)},
				Sort:     v4.ChannelSortName,
				Grouping: v4.ChannelGroupingDevice,
			}},
		))
	})
})

var _ = Describe("MigrateView", func() {
	It("Should lift a view with no variant", func(ctx SpecContext) {
		Expect(v4.MigrateView(ctx, v3.View{})).To(Equal(v4.View{}))
	})

	It("Should refuse a view of an unknown variant", func(ctx SpecContext) {
		type unknown struct{ v3.RangeView }
		Expect(v4.MigrateView(ctx, v3.View{Variant: unknown{}})).Error().
			To(MatchError(ContainSubstring("unknown View variant")))
	})
})
