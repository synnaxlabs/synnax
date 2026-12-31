// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Applied", func() {
	var (
		f   *fixture
		svc *runtime.Service
	)
	BeforeEach(func(ctx SpecContext) {
		f = openFixture(ctx)
		svc = MustSucceed(runtime.NewService(f.cfg))
	})
	appliedTo := func(
		ctx SpecContext,
		keys ...channel.Key,
	) (applied []runtime.Applied, err error) {
		err = f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			applied, err = svc.Applied(ctx, snap, keys...)
			return err
		})
		return applied, err
	}

	It("Should return the nearest rule of each channel, and leave out the others",
		func(ctx SpecContext) {
			var (
				engine  = f.createProject(ctx)
				folder  = f.createFolder(ctx, engine)
				inside  = f.createChannel(ctx, &folder, 0)
				beside  = f.createChannel(ctx, &folder, 0)
				own     = f.createChannel(ctx, &folder, 0)
				direct  = f.createChannel(ctx, &engine, 0)
				none    = f.createChannel(ctx, nil, 0)
				virtual = channel.Channel{
					Handle:     channeltestutil.UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
					Project:  direct.Project,
				}
			)
			f.write(ctx, func(tx gorp.Tx) error {
				return f.services.Channel.NewWriter(tx).Create(ctx, &virtual)
			})
			f.createRules(ctx,
				retention.Rule{Target: &engine, Keep: new(telem.Hour)},
				retention.Rule{Target: &folder},
				retention.Rule{Target: new(own.ResourceID())},
			)
			applied := MustSucceed(appliedTo(
				ctx,
				beside.Key(), own.Key(), none.Key(), virtual.Key(), direct.Key(),
				inside.Key(),
			))
			byTarget := make(map[string]channel.Keys, len(applied))
			for _, a := range applied {
				byTarget[a.Rule.Target.String()] = a.Channels
			}
			Expect(byTarget).To(Equal(map[string]channel.Keys{
				engine.String():           {direct.Key()},
				folder.String():           {beside.Key(), inside.Key()},
				own.ResourceID().String(): {own.Key()},
			}))
			f.createRules(ctx, retention.Rule{})
			Expect(appliedTo(ctx, none.Key())).To(HaveExactElements(SatisfyAll(
				HaveField("Rule.Target", BeNil()),
				HaveField("Channels", channel.Keys{none.Key()}),
			)))
		})

	It("Should return not found for a channel that does not exist",
		func(ctx SpecContext) {
			Expect(appliedTo(ctx, channel.Key(1<<20+9999))).Error().
				To(MatchError(query.ErrNotFound))
		})
})
