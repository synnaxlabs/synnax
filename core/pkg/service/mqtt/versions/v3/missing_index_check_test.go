// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 ICD format. The v1 migration reads it, and
// older task config formats use its inline fields.
package v3_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs lift a 0.62 read with an index field. An import into another Core lacks
// its channel, and an upgrade retires it. The time in the payload must stay the time of
// the samples, and beside data the index field must bind no channel.
var _ = Describe("The index field of a 0.62 read", func() {
	const pressure, clock, second channel.Key = 7, 6, 9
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
	timeField := func(key string, ch channel.Key) v3.ReadField {
		return v3.ReadField{
			Key:        key,
			Name:       key,
			Channel:    ch,
			Pointer:    "/" + key,
			DataType:   telem.TimestampT,
			TimeFormat: new(payload.TimeFormatUnixSec),
		}
	}
	value := func(disabled bool) v3.ReadField {
		key := "p"
		return v3.ReadField{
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
			upgrade, hasData bool,
			fields []v3.ReadField,
			unbound []string,
			want channel.Keys,
		) {
			var found map[channel.Key]icdv0.Channel
			switch {
			case upgrade:
				found = upgraded
			case hasData:
				found = imported
			}
			cfg := v3.ReadConfig{Inline: &v3.InlineRead{Entries: []v3.InlineEntry{
				{Topic: "plant", Index: "t", Fields: fields},
			}}}
			ic, ok := MustSucceed2(v3.ResolveReadConfig(
				ctx, nil, lookup(found), "Plant", &cfg,
				enumeration.NewPendingInterner().Intern,
				func(string, string) {},
			))
			Expect(ok).To(BeTrue())
			entry, isPlain := cfg.Entries[0].Variant.(v3.PlainReadEntry)
			Expect(isPlain).To(BeTrue())
			message := ic.Messages[0]
			disabled, messages := entry.Disabled, entry.Messages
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
			checker := MustSucceed(read.NewResolver(nil, lookup(existing)).NewChecker(
				ctx, nil, []read.Read{rd}, nil, map[icdv1.Key]icdv1.ICD{ic.Key: ic}, nil,
			))
			Expect(checker.Read(rd, nil)).To(Succeed())
			source := MustSucceed(checker.Bind(rd))
			Expect(source.Groups()).To(HaveExactElements(SatisfyAll(
				HaveField("Channels", want),
				HaveField("Stamped", true),
			)))
			samples := MustBeOk(MustSucceed2(source.Decode(document)))
			Expect(samples).To(HaveExactElements(HaveField("Stamp", stamp)))
		},
		Entry("with only the index channel missing",
			false, true,
			[]v3.ReadField{timeField("t", clock), value(false)},
			[]string{},
			channel.Keys{pressure},
		),
		Entry("with the index channel of its data",
			true, true,
			[]v3.ReadField{timeField("t", clock), value(false)},
			[]string{},
			channel.Keys{pressure},
		),
		Entry("with every channel missing",
			false, false,
			[]v3.ReadField{timeField("t", clock), value(false)},
			[]string{"p"},
			channel.Keys{pressure},
		),
		Entry("with a second time field",
			false, true,
			[]v3.ReadField{
				timeField("u", second), timeField("t", clock), value(false),
			},
			[]string{"u"},
			channel.Keys{second, pressure},
		),
		Entry("with only a time field",
			false, false,
			[]v3.ReadField{timeField("t", clock)},
			[]string{"t"},
			channel.Keys{clock},
		),
		Entry("with a time field and a disabled field",
			false, true,
			[]v3.ReadField{timeField("t", clock), value(true)},
			[]string{"t"},
			channel.Keys{clock},
		),
	)
})

var _ = Describe("The index field of a 0.62 read with an ICD", func() {
	It("Should be the time of the read and bind no channel beside data", func(
		ctx SpecContext,
	) {
		message, clock, value := uuid.New(), uuid.New(), uuid.New()
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
			Entries: []v2.ReadEntry{{Variant: v2.PlainReadEntry{
				Topic: "plant",
				Messages: []icdv0.ReadMessage{{
					Message: message,
					Index:   &clock,
					Bindings: []icdv0.ReadBinding{
						{Field: clock, Channel: 6}, {Field: value, Channel: 7},
					},
				}},
			}}},
		}))
		entry, isPlain := cfg.Entries[0].Variant.(v3.PlainReadEntry)
		Expect(isPlain).To(BeTrue())
		Expect(entry.Messages).To(Equal([]icdv1.ReadMessage{{
			Message:  message,
			Time:     &clock,
			Bindings: []icdv1.ReadBinding{{Field: value, Channel: 7}},
		}}))
	})
})
