// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs lift a 0.62 read with an index field. An import into another Core lacks
// its channel, and an upgrade retires it. The time in the payload must stay the time of
// the samples, and beside data the index field must bind no channel.
var _ = Describe("The index field of a 0.62 read", func() {
	const pressure, clock, second, level channel.Key = 7, 6, 9, 11
	var (
		stamp    = 1_700_000_000 * telem.SecondTS
		document = []byte(`{"t": 1700000000, "u": 1600000000, "p": 1.5}`)
		// chosen holds the channel that a person picks for each field that has none.
		chosen = map[string]channel.Key{"t": clock, "u": second, "p": pressure}
		// existing holds every channel once the person has picked.
		existing = map[channel.Key]icdv0.Channel{
			pressure: {Name: "p", DataType: telem.Float32T},
			clock:    {Name: "t", DataType: telem.TimestampT},
			second:   {Name: "u", DataType: telem.TimestampT},
		}
		// imported holds the data channel on a Core that never had the index channel.
		imported = map[channel.Key]icdv0.Channel{pressure: existing[pressure]}
		// upgraded holds the data channel and its index channel.
		upgraded = map[channel.Key]icdv0.Channel{
			pressure: {Name: "p", DataType: telem.Float32T, IndexKey: clock},
			clock: {
				Name:     "t",
				DataType: telem.TimestampT,
				Index:    true,
				IndexKey: clock,
			},
		}
		// other holds an index channel on the key of the second time field, and a data
		// channel on it. Two Cores can give one key to different channels.
		other = map[channel.Key]icdv0.Channel{
			second: {
				Name:     "u",
				DataType: telem.TimestampT,
				Index:    true,
				IndexKey: second,
			},
			level: {Name: "l", DataType: telem.Float32T, IndexKey: second},
		}
	)
	lookup := func(found map[channel.Key]icdv0.Channel) icdv0.Channels {
		return func(
			context.Context,
			gorp.Snapshot,
			[]channel.Key,
		) (map[channel.Key]icdv0.Channel, error) {
			return found, nil
		}
	}
	timeField := func(key string, ch channel.Key) v4.ReadField {
		return v4.ReadField{
			Key:        key,
			Name:       key,
			Channel:    ch,
			Pointer:    "/" + key,
			DataType:   telem.TimestampT,
			TimeFormat: new(payload.TimeFormatUnixSec),
		}
	}
	value := func(disabled bool) v4.ReadField {
		key := "p"
		return v4.ReadField{
			Key:      key,
			Name:     key,
			Disabled: disabled,
			Channel:  pressure,
			Pointer:  "/" + key,
			DataType: telem.Float32T,
		}
	}

	DescribeTable(
		"Should take the time in the payload once each data field has a channel",
		func(
			ctx SpecContext,
			found map[channel.Key]icdv0.Channel,
			fields []v4.ReadField,
			unbound []string,
			want channel.Keys,
		) {
			cfg := MustSucceed(v5.MigrateReadConfig(ctx, v4.ReadConfig{
				Endpoints: []v4.ReadEndpoint{{
					Key: "e", Method: v4.MethodGet, Index: "t", Fields: fields,
				}},
			}))
			resolved, ok := MustSucceed2(v5.ResolveReadConfig(
				ctx, nil, lookup(found), "Plant", &cfg,
				enumeration.NewPendingInterner().Intern,
				func(string, string) {},
			))
			Expect(ok).To(BeTrue())
			Expect(resolved.Further).To(BeEmpty())
			// The request goes before its reply in the ICD.
			ic, endpoint := resolved.ICD, cfg.Endpoints[0]
			message := ic.Messages[1]
			disabled, messages := endpoint.Disabled, endpoint.Messages
			Expect(disabled).To(BeFalse())
			p, isJSON := message.Payload.Variant.(icdv1.JSONPayload)
			Expect(isJSON).To(BeTrue())
			names := make(map[icdv1.FieldKey]string)
			for _, f := range p.Fields {
				names[f.Base().Key] = f.Base().Name
			}
			Expect(messages).To(HaveLen(1))
			empty := make([]string, 0, len(unbound))
			for i := range messages[0].Bindings {
				if b := &messages[0].Bindings[i]; b.Channel == 0 {
					empty = append(empty, names[b.Field])
					b.Channel = chosen[names[b.Field]]
				}
			}
			Expect(empty).To(Equal(unbound))

			// The Checker gets the ICD, so the Resolver retrieves none.
			rd := read.Read{ICD: ic.Key, Messages: messages}
			resolver := read.NewResolver(nil, lookup(existing))
			icds := map[icdv1.Key]icdv1.ICD{ic.Key: ic}
			checker := MustSucceed(
				resolver.NewChecker(ctx, nil, []read.Read{rd}, nil, icds, nil),
			)
			Expect(checker.Read(rd, nil)).To(Succeed())
			source := MustSucceed(checker.Bind(rd))
			Expect(source.Groups()).To(HaveExactElements(SatisfyAll(
				HaveField("Channels", want),
				HaveField("Stamped", true),
			)))
			samples := MustBeOK(MustSucceed2(source.Decode(document)))
			Expect(samples).To(HaveExactElements(HaveField("Stamp", stamp)))
		},
		Entry("with only the index channel missing",
			imported,
			[]v4.ReadField{timeField("t", clock), value(false)},
			[]string{},
			channel.Keys{pressure},
		),
		Entry("with the index channel of its data",
			upgraded,
			[]v4.ReadField{timeField("t", clock), value(false)},
			[]string{},
			channel.Keys{pressure},
		),
		Entry("with every channel missing",
			nil,
			[]v4.ReadField{timeField("t", clock), value(false)},
			[]string{"p"},
			channel.Keys{pressure},
		),
		Entry("with a second time field",
			imported,
			[]v4.ReadField{
				timeField("u", second), timeField("t", clock), value(false),
			},
			[]string{"u"},
			channel.Keys{second, pressure},
		),
		Entry("with a second time field on an index channel",
			other,
			[]v4.ReadField{
				timeField("u", second), timeField("t", clock), value(false),
			},
			[]string{"p"},
			channel.Keys{second, pressure},
		),
		Entry("with only a time field",
			nil,
			[]v4.ReadField{timeField("t", clock)},
			[]string{"t"},
			channel.Keys{clock},
		),
		Entry("with a time field and a disabled field",
			imported,
			[]v4.ReadField{timeField("t", clock), value(true)},
			[]string{"t"},
			channel.Keys{clock},
		),
	)

	It("Should not give a field the time of an index that is not its own", func(
		ctx SpecContext,
	) {
		onSecond := value(false)
		onSecond.Key, onSecond.Name = "l", "l"
		onSecond.Channel, onSecond.Pointer = level, "/l"
		fields := []v4.ReadField{
			timeField("u", second), onSecond, timeField("t", clock), value(false),
		}
		cfg := MustSucceed(v5.MigrateReadConfig(ctx, v4.ReadConfig{
			Endpoints: []v4.ReadEndpoint{{
				Key:    "e",
				Method: v4.MethodGet,
				Index:  "t",
				Fields: fields,
			}},
		}))
		resolved, ok := MustSucceed2(v5.ResolveReadConfig(
			ctx, nil, lookup(other), "Plant", &cfg,
			enumeration.NewPendingInterner().Intern,
			func(string, string) {},
		))
		Expect(ok).To(BeTrue())
		p, isJSON := resolved.ICD.Messages[1].Payload.Variant.(icdv1.JSONPayload)
		Expect(isJSON).To(BeTrue())
		names := make(map[icdv1.FieldKey]string)
		for _, f := range p.Fields {
			names[f.Base().Key] = f.Base().Name
		}
		// timed holds the name of the time field of each data field.
		timed := make(map[string]string)
		for _, c := range append([]v5.ReadConfig{cfg}, resolved.Further...) {
			rm := c.Endpoints[0].Messages[0]
			Expect(rm.Time).ToNot(BeNil())
			for _, b := range rm.Bindings {
				timed[names[b.Field]] = names[*rm.Time]
			}
		}
		Expect(timed).To(Equal(map[string]string{"l": "u", "p": "t"}))
	})
})
