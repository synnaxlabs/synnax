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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// resolveWrite stages old, then resolves it with found as the channels that exist. It
// returns the ICD, the resolved config, and the change that a note gave each path.
func resolveWrite(
	ctx context.Context,
	old v4.WriteConfig,
	found map[channel.Key]icdv0.Channel,
) (icdv1.ICD, v5.WriteConfig, map[string]string) {
	GinkgoHelper()
	cfg := MustSucceed(v5.MigrateWriteConfig(ctx, old))
	notes := make(map[string]string)
	ic, ok := MustSucceed2(v5.ResolveWriteConfig(
		ctx, nil, channelsOf(found), "Plant", &cfg,
		enumeration.NewPendingInterner().Intern,
		func(path, change string) { notes[path] = change },
	))
	Expect(ok).To(BeTrue())
	Expect(cfg.Inline).To(BeNil())
	return ic, cfg, notes
}

// writeFields returns the fields of the first message of ic, which must be JSON.
func writeFields(ic icdv1.ICD) []icdv1.JSONField {
	GinkgoHelper()
	return as[icdv1.JSONPayload](ic.Messages[0].Payload.Variant).Fields
}

// setpoint holds channel 42 of storedWriteConfig as a float64 channel.
var setpoint = map[channel.Key]icdv0.Channel{42: {DataType: telem.Float64T}}

var _ = Describe("ResolveWriteConfig", func() {
	It("Should return false for a config with nothing staged", func(ctx SpecContext) {
		cfg := v5.WriteConfig{}
		_, ok := MustSucceed2(
			v5.ResolveWriteConfig(ctx, nil, nil, "Plant", &cfg, nil, nil),
		)
		Expect(ok).To(BeFalse())
	})

	It("Should move each endpoint into a message of an ICD named after the task",
		func(ctx SpecContext) {
			ic, cfg, _ := resolveWrite(ctx, storedWriteConfig(), setpoint)
			Expect(ic.Name).To(Equal("Plant"))
			Expect(ic.Messages).To(HaveLen(2))
			Expect(ic.Messages[0].Name).To(Equal("PUT /setpoint"))
			Expect(ic.Messages[1].Name).To(Equal("POST /valve"))
			fields := writeFields(ic)
			Expect(fields).To(HaveLen(3))
			value := as[icdv1.FloatJSONField](fields[0].Variant)
			Expect(value.Name).To(Equal("value"))
			Expect(value.Pointer).To(Equal("/value"))
			unit := as[icdv1.StringJSONField](fields[1].Variant)
			Expect(unit.Pointer).To(Equal("/unit"))
			Expect(unit.Default).To(Equal(new("psi")))
			id := as[icdv1.UUIDJSONField](fields[2].Variant)
			Expect(id.Pointer).To(Equal("/request_id"))
			Expect(id.Default).To(Equal(&icdv1.UUIDDefault{
				Variant: icdv1.RandomUUIDDefault{},
			}))
			Expect(cfg.Endpoints[0].ICD).To(Equal(new(ic.Key)))
			Expect(cfg.Endpoints[0].Message.Message).To(Equal(ic.Messages[0].Key))
			Expect(cfg.Endpoints[1].ICD).To(Equal(new(ic.Key)))
			Expect(cfg.Endpoints[1].Message.Message).To(Equal(ic.Messages[1].Key))
			Expect(cfg.Endpoints[0].Message.Bindings[0]).To(Equal(icdv1.WriteBinding{
				Variant: icdv1.ChannelWriteBinding{
					WriteBaseBinding: icdv1.WriteBaseBinding{Field: value.Key},
					Channel:          42,
				},
			}))
		},
	)

	It("Should move a disabled endpoint into a message and keep it disabled",
		func(ctx SpecContext) {
			ic, cfg, _ := resolveWrite(ctx, storedWriteConfig(), setpoint)
			valve := cfg.Endpoints[1]
			Expect(valve.Disabled).To(BeTrue())
			Expect(valve.ICD).To(Equal(new(ic.Key)))
			Expect(valve.Message.Message).To(Equal(ic.Messages[1].Key))
		},
	)

	It("Should bind a new channel of the stored data type to a missing channel",
		func(ctx SpecContext) {
			old := storedWriteConfig()
			old.Endpoints[1].Channel.Name = "valve_cmd"
			ic, cfg, notes := resolveWrite(ctx, old, setpoint)
			binding := as[icdv1.ChannelWriteBinding](
				cfg.Endpoints[1].Message.Bindings[0].Variant,
			)
			Expect(binding.Channel).To(BeZero())
			Expect(binding.DataType).To(Equal(new(telem.Uint8T)))
			Expect(as[icdv1.JSONPayload](ic.Messages[1].Payload.Variant).Fields).
				To(HaveLen(1))
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.1.channel",
				`channel name "valve_cmd" of field value on POST /valve was dropped, `+
					"so a client names the new channel",
			))
		},
	)

	It("Should name the messages of endpoints with the same request apart",
		func(ctx SpecContext) {
			old := storedWriteConfig()
			old.Endpoints[1].Method, old.Endpoints[1].Path = v4.MethodPut, "/setpoint"
			ic, _, _ := resolveWrite(ctx, old, setpoint)
			Expect(ic.Messages[0].Name).To(Equal("PUT /setpoint"))
			Expect(ic.Messages[1].Name).To(Equal("PUT /setpoint (2)"))
		},
	)

	It("Should drop a null field with a note at its path", func(ctx SpecContext) {
		old := storedWriteConfig()
		old.Endpoints[0].Fields = append(old.Endpoints[0].Fields, v4.WriteField{})
		ic, _, notes := resolveWrite(ctx, old, setpoint)
		Expect(writeFields(ic)).To(HaveLen(3))
		Expect(notes).To(HaveKeyWithValue(
			"endpoints.0.fields.2",
			"a null field was dropped",
		))
	})

	It("Should place a channel with an empty pointer at the root of the body",
		func(ctx SpecContext) {
			old := storedWriteConfig()
			old.Endpoints[0].Channel.Pointer = ""
			old.Endpoints[0].Fields = nil
			ic, _, _ := resolveWrite(ctx, old, setpoint)
			fields := writeFields(ic)
			Expect(fields).To(HaveLen(1))
			Expect(fields[0].Base().Pointer).To(BeEmpty())
		},
	)

	It("Should give a channel with enum values states", func(ctx SpecContext) {
		old := storedWriteConfig()
		old.Endpoints = old.Endpoints[:1]
		old.Endpoints[0].Channel.EnumValues = []payload.EnumEntry{
			{Label: "LOW", Value: 10},
			{Label: "HIGH", Value: 90},
		}
		cfg := MustSucceed(v5.MigrateWriteConfig(ctx, old))
		in := enumeration.NewPendingInterner()
		ic, ok := MustSucceed2(v5.ResolveWriteConfig(
			ctx, nil, channelsOf(setpoint), "Plant", &cfg, in.Intern, nil,
		))
		Expect(ok).To(BeTrue())
		value := as[icdv1.FloatJSONField](writeFields(ic)[0].Variant)
		pending := in.Pending()
		Expect(pending).To(HaveLen(1))
		Expect(pending[0].Name).To(Equal("Plant: value"))
		Expect(value.States).To(Equal(&icdv1.States{
			Enumeration: pending[0].Key,
			Words: []icdv1.Word{
				{Text: "LOW", Entry: pending[0].Entries[0].Key},
				{Text: "HIGH", Entry: pending[0].Entries[1].Key},
			},
		}))
	})

	It("Should percent-encode each brace of a path, which named no path parameter",
		func(ctx SpecContext) {
			old := storedWriteConfig()
			old.Endpoints[0].Path = "/setpoint/{id}"
			ic, _, notes := resolveWrite(ctx, old, setpoint)
			Expect(ic.Messages[0].HTTP.Path).To(Equal("/setpoint/%7Bid%7D"))
			Expect(icd.CheckHTTPNames(*ic.Messages[0].HTTP)).To(BeEmpty())
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.0.path",
				"each brace was percent-encoded, because a name in braces is a "+
					"path parameter",
			))
		},
	)

	DescribeTable("Should refuse a write request whose method v5 removed",
		func(ctx SpecContext, method v4.Method) {
			old := storedWriteConfig()
			old.Endpoints[1].Method = method
			cfg := MustSucceed(v5.MigrateWriteConfig(ctx, old))
			Expect(v5.ResolveWriteConfig(
				ctx, nil, channelsOf(setpoint), "Plant", &cfg,
				enumeration.NewPendingInterner().Intern,
				func(string, string) {},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"endpoints.1.method: invalid method: "+string(method),
				),
			))
			Expect(cfg.Inline).ToNot(BeNil())
		},
		Entry("TRACE", v4.MethodTrace),
		Entry("CONNECT", v4.MethodConnect),
	)

	It("Should fail for a staged endpoint that the config does not hold",
		func(ctx SpecContext) {
			cfg := MustSucceed(v5.MigrateWriteConfig(ctx, storedWriteConfig()))
			cfg.Endpoints = cfg.Endpoints[:1]
			Expect(v5.ResolveWriteConfig(
				ctx, nil, channelsOf(setpoint), "Plant", &cfg, nil, nil,
			)).Error().To(MatchError(
				"staged endpoint valve is not an endpoint of the config",
			))
		},
	)
})

var _ = Describe("NoteWriteLift", func() {
	It("Should log each change with the config and the field", func() {
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		key := uuid.New()
		v5.NoteWriteLift(alamos.New("test", alamos.WithLogger(logger)), key)(
			"endpoints.1.channel",
			"channel name was dropped",
		)
		entries := logs.FilterMessage("changed an HTTP write field to v5").All()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].ContextMap()).To(Equal(map[string]any{
			"config": key.String(),
			"field":  "endpoints.1.channel",
			"change": "channel name was dropped",
		}))
	})
})
