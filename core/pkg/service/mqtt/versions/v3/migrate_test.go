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
	"context"
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("MigrateReadConfig", func() {
	It("Should drop the empty data type of each binding", func(ctx SpecContext) {
		field := uuid.New()
		old := v2.ReadConfig{Entries: []v2.ReadEntry{{Variant: v2.PlainReadEntry{
			Topic: "plant/a",
			Messages: []icdv0.ReadMessage{{
				Message:  uuid.New(),
				Bindings: []icdv0.ReadBinding{{Field: field, Channel: 7}},
			}},
		}}}}
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, old))
		plain, ok := cfg.Entries[0].Variant.(v3.PlainReadEntry)
		Expect(ok).To(BeTrue())
		Expect(plain.Topic).To(Equal("plant/a"))
		Expect(plain.Messages[0].Bindings).To(Equal([]icd.ReadBinding{
			{Field: field, Channel: 7},
		}))
	})

	DescribeTable("Should keep the data type of a tag, and drop an empty one",
		func(ctx SpecContext, stored telem.DataType, expected *telem.DataType) {
			old := v2.ReadConfig{Entries: []v2.ReadEntry{
				{
					Variant: v2.SparkplugReadEntry{
						Tag:      "flow",
						Channel:  7,
						DataType: stored,
					},
				},
			}}
			cfg := MustSucceed(v3.MigrateReadConfig(ctx, old))
			Expect(cfg.Entries[0].Variant).To(Equal(v3.SparkplugReadEntry{
				Tag: "flow", Channel: 7, DataType: expected,
			}))
		},
		Entry("a type that a person picked", telem.Int32T, new(telem.Int32T)),
		Entry("an empty type", telem.DataType(""), nil),
	)

	It("Should make the index field of each message its time field", func(
		ctx SpecContext,
	) {
		field := uuid.New()
		old := v2.ReadConfig{Entries: []v2.ReadEntry{{Variant: v2.PlainReadEntry{
			Topic: "plant/a",
			Messages: []icdv0.ReadMessage{{
				Message:  uuid.New(),
				Index:    &field,
				Bindings: []icdv0.ReadBinding{{Field: field, Channel: 7}},
			}},
		}}}}
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, old))
		plain, ok := cfg.Entries[0].Variant.(v3.PlainReadEntry)
		Expect(ok).To(BeTrue())
		Expect(plain.Messages[0].Time).To(HaveValue(Equal(field)))
	})

	It("Should keep the inline entries", func(ctx SpecContext) {
		inline := &v2.InlineRead{Entries: []v2.InlineEntry{{Topic: "plant/a"}}}
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{Inline: inline}))
		Expect(cfg.Inline).To(Equal(inline))
	})
})

var _ = Describe("ReadMigration", func() {
	It("Should lift each stored read config", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v2.ReadConfig]{DB: db}),
		)
		field := uuid.New()
		old := v2.ReadConfig{
			Key: uuid.New(),
			Entries: []v2.ReadEntry{{Variant: v2.PlainReadEntry{
				Topic: "plant/a",
				Messages: []icdv0.ReadMessage{{
					Message:  uuid.New(),
					Bindings: []icdv0.ReadBinding{{Field: field, Channel: 7}},
				}},
			}}},
		}
		Expect(gorp.NewCreate[uuid.UUID, *v2.ReadConfig]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v3.ReadConfig]{
			DB: db, Migrations: []gorp.Migration{v3.ReadMigration},
		}))
		var got v3.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v3.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v3.ReadConfig](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		plain, ok := got.Entries[0].Variant.(v3.PlainReadEntry)
		Expect(ok).To(BeTrue())
		Expect(plain.Messages[0].Bindings).To(Equal([]icd.ReadBinding{
			{Field: field, Channel: 7},
		}))
	})
})

var _ = Describe("ResolveReadConfig", func() {
	channels := func(
		context.Context,
		gorp.Snapshot,
		[]channel.Key,
	) (map[channel.Key]icdv0.Channel, error) {
		return map[channel.Key]icdv0.Channel{
			7: {Name: "level", DataType: telem.Float64T},
		}, nil
	}

	It("Should add each inline entry back, read from an ICD v1 message", func(
		ctx SpecContext,
	) {
		cfg := v3.ReadConfig{Inline: &v3.InlineRead{Entries: []v3.InlineEntry{{
			At:    0,
			Topic: "plant/a",
			Fields: []v3.ReadField{{
				Key:      "f1",
				Name:     "level",
				Channel:  7,
				Pointer:  "/level",
				DataType: telem.Float64T,
			}},
		}}}}
		ic, ok := MustSucceed2(v3.ResolveReadConfig(
			ctx,
			nil,
			channels,
			"Plant",
			&cfg,
			enumeration.NewPendingInterner().Intern,
			func(_, _ string) {},
		))
		Expect(ok).To(BeTrue())
		Expect(cfg.Inline).To(BeNil())
		Expect(cfg.Entries).To(HaveLen(1))
		plain, isPlain := cfg.Entries[0].Variant.(v3.PlainReadEntry)
		Expect(isPlain).To(BeTrue())
		Expect(plain.ICD).To(Equal(ic.Key))
		Expect(plain.Messages).To(HaveLen(1))
		Expect(plain.Messages[0].Message).To(Equal(ic.Messages[0].Key))
		Expect(plain.Messages[0].Bindings[0].Channel).To(Equal(channel.Key(7)))
	})

	DescribeTable("Should bind no channel that the upgrade removed",
		func(ctx SpecContext, index string, want ...channel.Key) {
			cfg := v3.ReadConfig{Inline: &v3.InlineRead{Entries: []v3.InlineEntry{{
				Topic: "plant/a",
				Index: index,
				Fields: []v3.ReadField{
					{
						Key:        "t",
						Name:       "time",
						Channel:    6,
						Pointer:    "/time",
						DataType:   telem.TimestampT,
						TimeFormat: new(payload.TimeFormatUnixSec),
					},
					{
						Key:      "f1",
						Name:     "level",
						Channel:  7,
						Pointer:  "/level",
						DataType: telem.Float64T,
					},
				},
			}}}}
			ic, ok := MustSucceed2(v3.ResolveReadConfig(
				ctx,
				nil,
				func(
					context.Context,
					gorp.Snapshot,
					[]channel.Key,
				) (map[channel.Key]icdv0.Channel, error) {
					return map[channel.Key]icdv0.Channel{
						6: {
							Name:     "time",
							DataType: telem.TimestampT,
							Index:    true,
							IndexKey: 6,
							Removed:  true,
						},
						7: {Name: "level", DataType: telem.Float64T, IndexKey: 6},
					}, nil
				},
				"Plant",
				&cfg,
				enumeration.NewPendingInterner().Intern,
				func(_, _ string) {},
			))
			Expect(ok).To(BeTrue())
			plain, isPlain := cfg.Entries[0].Variant.(v3.PlainReadEntry)
			Expect(isPlain).To(BeTrue())
			read := plain.Messages[0]
			Expect(lo.Map(read.Bindings, func(b icd.ReadBinding, _ int) channel.Key {
				return b.Channel
			})).To(Equal(want))
			if index == "" {
				Expect(read.Time).To(BeNil())
				return
			}
			p, isJSON := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
			Expect(isJSON).To(BeTrue())
			Expect(read.Time).To(HaveValue(Equal(p.Fields[0].Base().Key)))
		},
		Entry("when it is the index of the entry", "t", channel.Key(7)),
		Entry("when the entry has no index", "", channel.Key(0), channel.Key(7)),
	)

	It("Should make the index field of an inline entry the time field", func(
		ctx SpecContext,
	) {
		cfg := v3.ReadConfig{Inline: &v3.InlineRead{Entries: []v3.InlineEntry{{
			At:    0,
			Topic: "plant/a",
			Index: "t",
			Fields: []v3.ReadField{
				{
					Key:        "t",
					Name:       "time",
					Pointer:    "/time",
					DataType:   telem.TimestampT,
					TimeFormat: new(payload.TimeFormatUnixSec),
				},
				{
					Key:      "f1",
					Name:     "level",
					Channel:  7,
					Pointer:  "/level",
					DataType: telem.Float64T,
				},
			},
		}}}}
		ic, ok := MustSucceed2(v3.ResolveReadConfig(
			ctx,
			nil,
			channels,
			"Plant",
			&cfg,
			enumeration.NewPendingInterner().Intern,
			func(_, _ string) {},
		))
		Expect(ok).To(BeTrue())
		plain, isPlain := cfg.Entries[0].Variant.(v3.PlainReadEntry)
		Expect(isPlain).To(BeTrue())
		p, isJSON := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
		Expect(isJSON).To(BeTrue())
		Expect(plain.Messages[0].Time).To(HaveValue(Equal(p.Fields[0].Base().Key)))
	})

	It("Should give a field with enum values states, and note a change to them at "+
		"the path of its entry", func(ctx SpecContext) {
		cfg := v3.ReadConfig{Inline: &v3.InlineRead{Entries: []v3.InlineEntry{{
			At:    2,
			Topic: "plant/a",
			Fields: []v3.ReadField{{
				Key:      "f1",
				Name:     "mode",
				Pointer:  "/mode",
				DataType: telem.Float64T,
				EnumValues: []payload.EnumEntry{
					{Label: "ON", Value: 1},
					{Label: "BAD", Value: math.NaN()},
				},
			}},
		}}}}
		in := enumeration.NewPendingInterner()
		var notes []string
		ic, ok := MustSucceed2(v3.ResolveReadConfig(
			ctx,
			nil,
			channels,
			"Plant",
			&cfg,
			in.Intern,
			func(path, change string) { notes = append(notes, path+": "+change) },
		))
		Expect(ok).To(BeTrue())
		pending := in.Pending()
		Expect(pending).To(HaveLen(1))
		Expect(pending[0].Name).To(Equal("Plant: mode"))
		p, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
		f, isFloat := MustBeOK(p, ok).Fields[0].Variant.(icd.FloatJSONField)
		Expect(isFloat).To(BeTrue())
		Expect(f.States).To(Equal(&icd.States{
			Enumeration: pending[0].Key,
			Words:       []icd.Word{{Text: "ON", Entry: pending[0].Entries[0].Key}},
		}))
		Expect(notes).To(Equal([]string{
			`entries.2.fields.0: enum label "BAD" was dropped: its value NaN is not ` +
				"finite",
		}))
	})
})

var _ = Describe("MigrateEdgeTag", func() {
	name := func(s string) *string { return &s }
	DescribeTable("Should hold the command channel of a tag in one union",
		func(ctx SpecContext, old v2.EdgeTag, want v3.EdgeCommandVariant) {
			old.Name = "setpoint"
			tag := MustSucceed(v3.MigrateEdgeTag(ctx, old))
			Expect(tag.Name).To(Equal("setpoint"))
			Expect(tag.Command.Variant).To(Equal(want))
		},
		Entry("no key and no name", v2.EdgeTag{}, v3.NoneEdgeCommand{}),
		Entry("an empty name", v2.EdgeTag{CommandChannelName: name("")},
			v3.NoneEdgeCommand{}),
		Entry("a key", v2.EdgeTag{CommandChannel: 7},
			v3.ChannelEdgeCommand{Channel: 7}),
		Entry("a key and a name",
			v2.EdgeTag{CommandChannel: 7, CommandChannelName: name("a_cmd")},
			v3.ChannelEdgeCommand{Channel: 7}),
		Entry("a name and no key", v2.EdgeTag{CommandChannelName: name("a_cmd")},
			v3.CreateEdgeCommand{Name: "a_cmd"}),
	)

	It("Should lift the tags of each stored edge config", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v2.EdgeConfig]{DB: db}),
		)
		old := v2.EdgeConfig{Key: uuid.New(), Tags: []v2.EdgeTag{
			{Key: "a", Name: "a", CommandChannel: 7},
			{Key: "b", Name: "b", CommandChannelName: name("b_cmd")},
			{Key: "c", Name: "c"},
		}}
		Expect(gorp.NewCreate[uuid.UUID, *v2.EdgeConfig]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v3.EdgeConfig]{
			DB: db, Migrations: []gorp.Migration{v3.EdgeMigration},
		}))
		var got v3.EdgeConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v3.EdgeConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v3.EdgeConfig](old.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Tags).To(HaveLen(3))
		Expect(got.Tags[0].Command.Variant).To(Equal(v3.ChannelEdgeCommand{Channel: 7}))
		Expect(
			got.Tags[1].Command.Variant,
		).To(Equal(v3.CreateEdgeCommand{Name: "b_cmd"}))
		Expect(got.Tags[2].Command.Variant).To(Equal(v3.NoneEdgeCommand{}))
	})
})
