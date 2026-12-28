// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Draft", func() {
	const day = 24 * telem.Hour
	var (
		tx     gorp.Tx
		target *resource.ID
		now    telem.TimeStamp
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		target = new(group.ResourceID(createFolder(ctx, tx, "Vibration rig").Key))
		now = telem.NewTimeStamp(clock.Now())
	})

	It("Should start a rule of a target with none in 24 hours, and store nothing", func(
		ctx SpecContext,
	) {
		r := retention.Rule{Key: uuid.New(), Target: target, Keep: new(day)}
		draft, starts := MustSucceed2(svc.Draft(ctx, tx, r))
		r.Key = uuid.Nil()
		Expect(draft).To(Equal(r))
		Expect(starts).To(Equal(now.Add(day)))
		Expect(svc.NewRetrieve().Count(ctx, tx)).To(BeZero())
	})

	DescribeTable("Should take the place of the rule that the target has",
		func(ctx SpecContext, whole bool, keep telem.TimeSpan, restarts bool) {
			if whole {
				target = nil
			}
			// The rule of another target must not take part.
			other := createFolder(ctx, tx, "Other rig")
			stored := retention.Rule{Target: target, Keep: new(30 * day)}
			Expect(svc.NewWriter(tx).CreateMany(ctx, &[]retention.Rule{{
				Target: new(group.ResourceID(other.Key)),
				Keep:   new(day),
			}})).To(Succeed())
			Expect(svc.NewWriter(tx).Create(ctx, &stored)).To(Succeed())
			clock.Advance((2 * day).Duration())
			draft, starts := MustSucceed2(
				svc.Draft(ctx, tx, retention.Rule{Target: target, Keep: &keep}),
			)
			Expect(draft.Key).To(Equal(stored.Key))
			Expect(*draft.Keep).To(Equal(keep))
			if restarts {
				Expect(starts).To(Equal(now.Add(3 * day)))
			} else {
				Expect(starts).To(Equal(now.Add(day)))
			}
		},
		Entry("and keep its start with the same time", false, 30*day, false),
		Entry("and keep its start with a longer time", false, 31*day, false),
		Entry("and start again with a shorter time", false, 29*day, true),
		Entry("and find the rule of the whole Core", true, 30*day, false),
	)

	DescribeTable("Should refuse a target that does not exist",
		func(ctx SpecContext, id func() resource.ID) {
			Expect(svc.Draft(ctx, tx, retention.Rule{Target: new(id())})).Error().
				To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("target: ")),
				))
		},
		Entry("a folder", func() resource.ID { return group.ResourceID(uuid.New()) }),
		Entry("a project", func() resource.ID {
			return project.ResourceID(uuid.New())
		}),
		Entry("a channel", func() resource.ID { return channel.ResourceID(1 << 19) }),
	)

	It("Should refuse a rule that a save refuses", func(ctx SpecContext) {
		Expect(svc.Draft(ctx, tx, retention.Rule{
			Target:     target,
			KeepLonger: []retention.Protection{{}, {}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("another entry has the same label")),
		))
		Expect(svc.Draft(ctx, tx, retention.Rule{
			Target: target, Keep: new(telem.Minute),
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("keep: ")),
		))
	})
})
