// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CreateTimeOf", func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node, chs, calcs := openService(ctx)
		db, channels, svc = node.DB, chs, calcs
	})
	// source creates a virtual channel in folder, or at the root when folder is nil.
	source := func(ctx SpecContext, name string, folder *group.Key) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Handle: name, Group: folder, DataType: telem.Float64T, Virtual: true,
		}
		channeltestutil.Create(ctx, db, channels, &ch)
		return ch.Key()
	}
	timeOf := func(
		ctx SpecContext,
		source channel.Key,
		output channel.Channel,
	) (key channel.Key, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			key, err = svc.NewWriter(tx).CreateTimeOf(ctx, source, output)
			return err
		})
		return key, err
	}
	expression := func(ctx SpecContext, output channel.Key) string {
		GinkgoHelper()
		var c calculation.Calculation
		Expect(svc.NewRetrieve().Where(calculation.MatchOutputs(output)).Entry(&c).
			Exec(ctx, db)).To(Succeed())
		return c.Expression
	}

	It("Should create a timestamp channel of the times of the source", func(
		ctx SpecContext,
	) {
		key := MustSucceed(timeOf(ctx, source(ctx, "ai_0", nil), channel.Channel{
			Handle:      "daq_time",
			Name:        "DAQ time",
			Description: "the clock of the rack",
		}))
		var output channel.Channel
		Expect(channels.NewRetrieve().Where(channel.MatchKeys(key)).Entry(&output).
			Exec(ctx, db)).To(Succeed())
		Expect(output.Handle).To(Equal("daq_time"))
		Expect(output.Name).To(Equal("DAQ time"))
		Expect(output.Description).To(Equal("the clock of the rack"))
		Expect(output.DataType).To(Equal(telem.TimestampT))
		Expect(output.Virtual).To(BeTrue())
		Expect(expression(ctx, key)).To(Equal("return time.of(ai_0)"))
	})

	It("Should name a source in a folder by its path, in quotes when Arc needs "+
		"them", func(ctx SpecContext) {
		folder := group.Group{
			Name: "test stand", Handle: "test_stand", Scope: resource.TypeChannel,
		}
		Expect(gorp.NewCreate[group.Key, *group.Group]().Entry(&folder).
			Exec(ctx, db)).To(Succeed())
		key := MustSucceed(timeOf(
			ctx,
			source(ctx, "ai-1", &folder.Key),
			channel.Channel{Handle: "stand_time"},
		))
		Expect(expression(ctx, key)).To(Equal("return time.of('test_stand.ai-1')"))
	})

	It("Should fail for a source that does not exist", func(ctx SpecContext) {
		Expect(timeOf(ctx, 1048999, channel.Channel{Handle: "lost_time"})).Error().
			To(MatchError(query.ErrNotFound))
	})

	Describe("TimesOf", func() {
		It("Should return the channels of the times of the source alone, by key", func(
			ctx SpecContext,
		) {
			ai0, ai1 := source(ctx, "ai_0", nil), source(ctx, "ai_1", nil)
			first := MustSucceed(timeOf(ctx, ai0, channel.Channel{Handle: "daq_time"}))
			second := MustSucceed(timeOf(ctx, ai0, channel.Channel{Handle: "ai_time"}))
			MustSucceed(timeOf(ctx, ai1, channel.Channel{Handle: "other_time"}))
			Expect(svc.TimesOf(ctx, db, ai0)).To(Equal(channel.Keys{first, second}))
		})

		It("Should leave out a calculation that does more than read the times", func(
			ctx SpecContext,
		) {
			ai0 := source(ctx, "ai_0", nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				c := calculation.Calculation{
					Expression: "return time.of(ai_0) + 1s",
				}
				_, err := svc.NewWriter(tx).
					CreateOutput(ctx, &c, channel.Channel{Handle: "late_time"})
				return err
			})).To(Succeed())
			Expect(svc.TimesOf(ctx, db, ai0)).To(BeEmpty())
		})

		It("Should fail for a source that does not exist", func(ctx SpecContext) {
			Expect(svc.TimesOf(ctx, db, 1048999)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
