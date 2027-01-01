// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("LiftInline", func() {
	// input is an input of a task config.
	type input struct {
		key      string
		channel  channel.Key
		unit     string
		scale    *scale.Key
		disabled bool
	}
	var (
		node     testutil.Node
		channels *channel.Service
		svc      *scale.Service
		ins      alamos.Instrumentation
		logs     *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		channels = channeltestutil.OpenService(
			ctx,
			node,
			MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB})),
			channeltestutil.OpenGroups(ctx, node.DB),
		)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB}))
		ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
	})
	// lift lifts scales onto inputs for the task "Stand" and creates the records.
	lift := func(
		ctx context.Context,
		channels *channel.Service,
		scales []scale.Inline,
		inputs ...*input,
	) {
		GinkgoHelper()
		create := MustSucceed(svc.LiftInline(
			ctx,
			node.DB,
			ins,
			channels,
			"Stand",
			&scale.InlineList{Scales: scales},
			lo.Map(inputs, func(in *input, _ int) scale.InlineInput {
				return scale.InlineInput{
					Key:     in.key,
					Channel: in.channel,
					Unit:    in.unit,
					Use:     func(key scale.Key) { in.scale = &key },
					Disable: func() { in.disabled = true },
				}
			}),
		))
		if create == nil {
			return
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return create(ctx, tx)
		})).To(Succeed())
	}
	stored := func(ctx context.Context) []scale.Scale {
		GinkgoHelper()
		var found []scale.Scale
		Expect(svc.NewRetrieve().Entries(&found).Exec(ctx, node.DB)).To(Succeed())
		return found
	}
	createChannel := func(ctx context.Context) (channel.Key, string) {
		GinkgoHelper()
		key := MustSucceed(
			channeltestutil.CreateVirtual(ctx, node.DB, channels, 1),
		)[0]
		var ch channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, node.DB)).To(Succeed())
		return key, ch.Handle
	}

	It("Should point an input at a record named after its channel", func(
		ctx SpecContext,
	) {
		key, name := createChannel(ctx)
		in := &input{key: "a", channel: key, unit: "V"}
		lift(ctx, channels, []scale.Inline{{Channel: "a", Curve: &line}}, in)
		scales := stored(ctx)
		Expect(scales).To(HaveLen(1))
		Expect(in.scale).To(HaveValue(Equal(scales[0].Key)))
		Expect(in.disabled).To(BeFalse())
		Expect(scales[0]).To(Equal(scale.Scale{
			Key:     scales[0].Key,
			Handle:  scales[0].Handle,
			Name:    name,
			RawUnit: "V",
			Curve:   line,
		}))
	})

	DescribeTable("Should give a record a name with no spaces at its ends",
		func(ctx SpecContext, name string, expected types.GomegaMatcher) {
			key, _ := createChannel(ctx)
			// A write past the table runs no check, as a Core that takes any channel
			// name runs none.
			Expect(gorp.NewUpdate[channel.Key, *channel.Channel]().
				Where(gorp.MatchKeys[channel.Key, *channel.Channel](key)).
				Change(func(_ gorp.Context, ch *channel.Channel) *channel.Channel {
					ch.Name = name
					return ch
				}).
				Exec(ctx, node.DB)).To(Succeed())
			in := &input{key: "a", channel: key}
			lift(ctx, channels, []scale.Inline{{Channel: "a", Curve: &line}}, in)
			Expect(stored(ctx)).To(HaveExactElements(HaveField("Name", expected)))
		},
		Entry("a channel name with a space at the end", "PT-1 ", Equal("PT-1")),
		Entry("a channel name of only spaces", "  ", HavePrefix("Scale ")),
	)

	It("Should keep the units that a scale names over the unit of its input", func(
		ctx SpecContext,
	) {
		lift(ctx, channels, []scale.Inline{
			{Channel: "a", Curve: &line, RawUnit: "A", ScaledUnit: "psi"},
		}, &input{key: "a", unit: "V"})
		Expect(stored(ctx)).To(HaveExactElements(SatisfyAll(
			HaveField("RawUnit", "A"), HaveField("ScaledUnit", "psi"),
		)))
	})

	It("Should name a record after the task without a channel, and number a taken name",
		func(ctx SpecContext) {
			a, b := &input{key: "a"}, &input{key: "b"}
			lift(ctx, channels, []scale.Inline{
				{Channel: "a", Curve: &line}, {Channel: "b", Curve: &line},
			}, a, b)
			names := lo.Map(stored(ctx), func(s scale.Scale, _ int) string {
				return s.Name
			})
			Expect(names).To(ConsistOf("Stand", "Stand (1)"))
			Expect(a.scale).ToNot(Equal(b.scale))
		},
	)

	It("Should name a record after the task with no channel service", func(
		ctx SpecContext,
	) {
		key, _ := createChannel(ctx)
		lift(
			ctx, nil, []scale.Inline{{Channel: "a", Curve: &line}},
			&input{key: "a", channel: key},
		)
		Expect(stored(ctx)).To(HaveExactElements(HaveField("Name", "Stand")))
	})

	It("Should disable an input whose scale was not finished, and log it", func(
		ctx SpecContext,
	) {
		in, other := &input{key: "a"}, &input{key: "b"}
		lift(ctx, channels, []scale.Inline{{Channel: "a"}}, in, other)
		Expect(in.disabled).To(BeTrue())
		Expect(in.scale).To(BeNil())
		Expect(other.disabled).To(BeFalse())
		Expect(stored(ctx)).To(BeEmpty())
		Expect(logs.All()).To(HaveExactElements(HaveField(
			"ContextMap()", HaveKeyWithValue("task", "Stand"),
		)))
	})

	It("Should skip a scale whose input is gone", func(ctx SpecContext) {
		lift(ctx, channels, []scale.Inline{{Channel: "gone", Curve: &line}})
		Expect(stored(ctx)).To(BeEmpty())
		Expect(logs.All()).To(BeEmpty())
	})

	It("Should return no write without a list", func(ctx SpecContext) {
		Expect(svc.LiftInline(
			ctx, node.DB, ins, channels, "Stand", nil, nil,
		)).To(BeNil())
	})
})
