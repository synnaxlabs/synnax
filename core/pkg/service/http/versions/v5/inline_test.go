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
	"maps"
	"math"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// channelsOf returns the lookup of channels in which found holds every channel.
func channelsOf(found map[channel.Key]icdv0.Channel) icdv0.Channels {
	return func(
		context.Context,
		gorp.Snapshot,
		[]channel.Key,
	) (map[channel.Key]icdv0.Channel, error) {
		return found, nil
	}
}

// resolve resolves cfg with found as the channels that exist. It returns the ICD, the
// resolved config, and each path that a note named. No endpoint may have two times.
func resolve(
	ctx context.Context,
	cfg v5.ReadConfig,
	found map[channel.Key]icdv0.Channel,
) (icdv1.ICD, v5.ReadConfig, []string) {
	GinkgoHelper()
	resolved, cfg, notes := resolveSplit(ctx, cfg, found)
	Expect(resolved.Further).To(BeEmpty())
	return resolved.ICD, cfg, notes
}

// resolveSplit resolves cfg as resolve does, for endpoints that can have two times.
func resolveSplit(
	ctx context.Context,
	cfg v5.ReadConfig,
	found map[channel.Key]icdv0.Channel,
) (v5.ResolvedRead, v5.ReadConfig, []string) {
	GinkgoHelper()
	var notes []string
	resolved, ok := MustSucceed2(v5.ResolveReadConfig(
		ctx, nil, channelsOf(found), "Plant", &cfg,
		enumeration.NewPendingInterner().Intern,
		func(path, _ string) { notes = append(notes, path) },
	))
	Expect(ok).To(BeTrue())
	Expect(cfg.Inline).To(BeNil())
	return resolved, cfg, notes
}

// staged returns a v5 config whose endpoints read fields, with the requests and fields
// staged. An endpoint with no method polls with GET, as the Console stored it.
func staged(ctx context.Context, endpoints ...v4.ReadEndpoint) v5.ReadConfig {
	GinkgoHelper()
	for i := range endpoints {
		if endpoints[i].Method == "" {
			endpoints[i].Method = v4.MethodGet
		}
	}
	return MustSucceed(v5.MigrateReadConfig(ctx, v4.ReadConfig{Endpoints: endpoints}))
}

// jsonFields returns the fields of the reply of the first endpoint in ic, which must be
// JSON. Its request goes before it.
func jsonFields(ic icdv1.ICD) []icdv1.JSONField {
	GinkgoHelper()
	return as[icdv1.JSONPayload](ic.Messages[1].Payload.Variant).Fields
}

// as returns v as a T, and fails the spec when v is not a T.
func as[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}

// check runs each read of cfg through the read check, against ic and found.
func check(
	ctx context.Context,
	ic icdv1.ICD,
	cfg v5.ReadConfig,
	found map[channel.Key]icdv0.Channel,
) error {
	GinkgoHelper()
	// The Checker gets ic, so the Resolver retrieves no ICD.
	resolver := read.NewResolver(nil, channelsOf(found))
	var reads []read.Read
	for i, ep := range cfg.Endpoints {
		if ep.ICD != nil {
			reads = append(reads, read.Read{
				Path:     []string{"endpoints", strconv.Itoa(i)},
				ICD:      *ep.ICD,
				Messages: ep.Messages,
			})
		}
	}
	c := MustSucceed(resolver.NewChecker(
		ctx, nil, reads, nil, map[icdv1.Key]icdv1.ICD{ic.Key: ic}, nil,
	))
	for _, rd := range reads {
		if err := c.Read(rd, nil); err != nil {
			return err
		}
	}
	return nil
}

var _ = Describe("ResolveReadConfig", func() {
	It("Should return false for a config with no inline fields", func(ctx SpecContext) {
		cfg := v5.ReadConfig{}
		_, ok := MustSucceed2(
			v5.ResolveReadConfig(ctx, nil, nil, "Plant", &cfg, nil, nil),
		)
		Expect(ok).To(BeFalse())
	})

	It("Should name each request after the method and path of its endpoint, and its "+
		"reply after the request", func(ctx SpecContext) {
		ic, cfg, _ := resolve(ctx, staged(
			ctx,
			v4.ReadEndpoint{Key: "a", Method: "GET", Path: "/a"},
			v4.ReadEndpoint{Key: "b", Method: "GET", Path: "/a"},
			v4.ReadEndpoint{Key: "c", Method: "POST", Path: "/c"},
		), nil)
		Expect(ic.Name).To(Equal("Plant"))
		names := make([]string, len(ic.Messages))
		for i, m := range ic.Messages {
			names[i] = m.Name
		}
		Expect(names).To(Equal([]string{
			"GET /a", "GET /a response",
			"GET /a (2)", "GET /a response (2)",
			"POST /c", "POST /c response",
		}))
		for i, ep := range cfg.Endpoints {
			request, reply := ic.Messages[2*i], ic.Messages[2*i+1]
			Expect(*ep.ICD).To(Equal(ic.Key))
			Expect(ep.Request).ToNot(BeNil())
			Expect(ep.Request.Message).To(Equal(request.Key))
			Expect(request.Replies).To(Equal([]icdv1.MessageKey{reply.Key}))
			Expect(ep.Messages).To(HaveLen(1))
			Expect(ep.Messages[0].Message).To(Equal(reply.Key))
		}
	})

	It("Should bind each field to its channel and keep the fields of the endpoint",
		func(ctx SpecContext) {
			ic, cfg, _ := resolve(ctx, staged(ctx, v4.ReadEndpoint{
				Key:   "ep",
				Path:  "/values",
				Index: "t",
				Fields: []v4.ReadField{
					{Key: "t", Channel: 6, Pointer: "/t", DataType: telem.TimestampT},
					{Key: "p", Channel: 7, Pointer: "/p", DataType: telem.Float32T},
					{Key: "off", Channel: 8, Pointer: "/off", Disabled: true},
				},
			}), map[channel.Key]icdv0.Channel{
				6: {DataType: telem.TimestampT, Index: true},
				7: {DataType: telem.Float32T, IndexKey: 6},
			})
			fields := jsonFields(ic)
			Expect(fields).To(HaveLen(3))
			read := cfg.Endpoints[0].Messages[0]
			Expect(*read.Time).To(Equal(fields[0].Base().Key))
			Expect(read.Bindings).To(Equal([]icdv1.ReadBinding{
				{Field: fields[1].Base().Key, Channel: 7},
			}))
		},
	)

	DescribeTable("Should turn a fill value into the default of its field",
		func(
			ctx SpecContext,
			f v4.ReadField,
			fallback func(icdv1.JSONFieldVariant) any,
			expected any,
		) {
			f.Key, f.Pointer, f.Optional = "f", "/f", true
			ic, _, notes := resolve(ctx, staged(ctx, v4.ReadEndpoint{
				Key:    "ep",
				Fields: []v4.ReadField{f},
			}), nil)
			Expect(notes).To(BeEmpty())
			Expect(fallback(jsonFields(ic)[0].Variant)).To(Equal(expected))
		},
		Entry(
			"a float",
			v4.ReadField{DataType: telem.Float64T, FillValue: new(any(2.5))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.FloatJSONField](v).Default
			},
			payload.Float(2.5),
		),
		Entry(
			"an integer",
			v4.ReadField{DataType: telem.Int32T, FillValue: new(any(-4))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.IntegerJSONField](v).Default
			},
			payload.Integer(-4),
		),
		Entry(
			"the label of an enum",
			v4.ReadField{
				DataType:   telem.Uint8T,
				EnumValues: []payload.EnumEntry{{Label: "running", Value: 2}},
				FillValue:  new(any("running")),
			},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.UnsignedJSONField](v).Default
			},
			payload.Unsigned(2),
		),
		Entry(
			"a boolean",
			v4.ReadField{DataType: telem.BooleanT, FillValue: new(any(true))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.BooleanJSONField](v).Default
			},
			true,
		),
		Entry(
			"a JSON value",
			v4.ReadField{
				DataType:  telem.JSONT,
				FillValue: new(any(map[string]any{"a": 1})),
			},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.JSONJSONField](v).Default
			},
			`{"a":1}`,
		),
		Entry(
			"a string",
			v4.ReadField{DataType: telem.StringT, FillValue: new(any("idle"))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.StringJSONField](v).Default
			},
			"idle",
		),
		Entry(
			"the JSON text of a number for a string",
			v4.ReadField{DataType: telem.StringT, FillValue: new(any(3))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.StringJSONField](v).Default
			},
			"3",
		),
		Entry(
			"the JSON text of a boolean for a string",
			v4.ReadField{DataType: telem.StringT, FillValue: new(any(true))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.StringJSONField](v).Default
			},
			"true",
		),
		Entry(
			"a timestamp in the time format of its field",
			v4.ReadField{
				DataType:   telem.TimestampT,
				TimeFormat: new(payload.TimeFormatUnixSec),
				FillValue:  new(any(3)),
			},
			func(v icdv1.JSONFieldVariant) any {
				return as[icdv1.TimestampJSONField](v).Default.Variant
			},
			icdv1.ConstantTimestampDefault{Value: telem.TimeStamp(3 * telem.Second)},
		),
		Entry(
			"a UUID",
			v4.ReadField{
				DataType:  telem.UUIDT,
				FillValue: new(any("f81d4fae-7dec-11d0-a765-00a0c91e6bf6")),
			},
			func(v icdv1.JSONFieldVariant) any {
				return as[icdv1.UUIDJSONField](v).Default.Variant
			},
			icdv1.ConstantUUIDDefault{
				Value: uuid.MustParse("f81d4fae-7dec-11d0-a765-00a0c91e6bf6"),
			},
		),
		Entry(
			"bytes",
			v4.ReadField{DataType: telem.BytesT, FillValue: new(any("AQI="))},
			func(v icdv1.JSONFieldVariant) any {
				return *as[icdv1.BytesJSONField](v).Default
			},
			"AQI=",
		),
	)

	It("Should keep a fill value when the lift drops an enum entry", func(
		ctx SpecContext,
	) {
		ic, _, _ := resolve(ctx, staged(ctx, v4.ReadEndpoint{
			Key: "ep",
			Fields: []v4.ReadField{{
				Key:      "f",
				Pointer:  "/f",
				Optional: true,
				DataType: telem.Int32T,
				EnumValues: []payload.EnumEntry{
					{Label: "half", Value: 0.5},
					{Label: "on", Value: 1},
				},
				FillValue: new(any("on")),
			}},
		}), nil)
		f := as[icdv1.IntegerJSONField](jsonFields(ic)[0].Variant)
		Expect(f.States.Words).To(HaveExactElements(HaveField("Text", "on")))
		Expect(f.Default).To(HaveValue(Equal(payload.Integer(1))))
	})

	It("Should give a field with enum values states, and read a fill value that is "+
		"one of them", func(ctx SpecContext) {
		cfg := staged(ctx, v4.ReadEndpoint{
			Key: "ep",
			Fields: []v4.ReadField{{
				Key:      "mode",
				Pointer:  "/mode",
				Optional: true,
				DataType: telem.Uint8T,
				EnumValues: []payload.EnumEntry{
					{Label: "faulted", Value: 3},
					{Label: "idle", Value: 1},
					{Label: "running", Value: 2},
				},
				FillValue: new(any("running")),
			}},
		})
		in := enumeration.NewPendingInterner()
		ic, ok := MustSucceed2(v5.ResolveReadConfig(
			ctx, nil, channelsOf(nil), "Plant", &cfg, in.Intern, nil,
		))
		Expect(ok).To(BeTrue())
		f := as[icdv1.UnsignedJSONField](jsonFields(ic.ICD)[0].Variant)
		Expect(f.Default).To(HaveValue(Equal(payload.Unsigned(2))))
		pending := in.Pending()
		Expect(pending).To(HaveLen(1))
		Expect(pending[0].Name).To(Equal("Plant: " + f.Name))
		Expect(pending[0].Entries).To(HaveExactElements(
			SatisfyAll(HaveField("Value", 3.0), HaveField("Name", "faulted")),
			SatisfyAll(HaveField("Value", 1.0), HaveField("Name", "idle")),
			SatisfyAll(HaveField("Value", 2.0), HaveField("Name", "running")),
		))
		Expect(f.States).To(Equal(&icdv1.States{
			Enumeration: pending[0].Key,
			Words: []icdv1.Word{
				{Text: "faulted", Entry: pending[0].Entries[0].Key},
				{Text: "idle", Entry: pending[0].Entries[1].Key},
				{Text: "running", Entry: pending[0].Entries[2].Key},
			},
		}))
	})

	It("Should note a change to the states of a field at its path in the config",
		func(ctx SpecContext) {
			cfg := staged(ctx, v4.ReadEndpoint{
				Key: "ep",
				Fields: []v4.ReadField{{
					Key:      "mode",
					Pointer:  "/mode",
					DataType: telem.Float64T,
					EnumValues: []payload.EnumEntry{
						{Label: "on", Value: 1},
						{Label: "bad", Value: math.NaN()},
					},
				}},
			})
			cfg.Endpoints = append([]v5.ReadEndpoint{{Key: "other"}}, cfg.Endpoints...)
			var changes []string
			MustSucceed2(v5.ResolveReadConfig(
				ctx,
				nil,
				channelsOf(nil),
				"Plant",
				&cfg,
				enumeration.NewPendingInterner().Intern,
				func(path, change string) { changes = append(changes, path+": "+change) },
			))
			Expect(changes).To(Equal([]string{
				`endpoints.1.fields.0: enum label "bad" was dropped: its value NaN is ` +
					"not finite",
			}))
		},
	)

	It("Should drop a fill value that does not convert", func(ctx SpecContext) {
		ic, _, notes := resolve(ctx, staged(ctx, v4.ReadEndpoint{
			Key: "ep",
			Fields: []v4.ReadField{{
				Key:       "f",
				Pointer:   "/f",
				DataType:  telem.Float64T,
				FillValue: new(any("high")),
			}},
		}), nil)
		Expect(notes).To(Equal([]string{"endpoints.0.fields.0"}))
		Expect(as[icdv1.FloatJSONField](jsonFields(ic)[0].Variant).Default).
			To(BeNil())
	})

	It("Should give an optional float field with no fill value the default NaN",
		func(ctx SpecContext) {
			ic, _, notes := resolve(ctx, staged(ctx, v4.ReadEndpoint{
				Key: "ep",
				Fields: []v4.ReadField{
					{Key: "o", Pointer: "/o", Optional: true, DataType: telem.Float32T},
					{Key: "r", Pointer: "/r", DataType: telem.Float64T},
				},
			}), nil)
			Expect(notes).To(BeEmpty())
			fields := jsonFields(ic)
			d := as[icdv1.FloatJSONField](fields[0].Variant).Default
			Expect(d).ToNot(BeNil())
			Expect(math.IsNaN(float64(*d))).To(BeTrue())
			Expect(as[icdv1.FloatJSONField](fields[1].Variant).Default).To(BeNil())
		},
	)

	It("Should note an optional field with no fill value that is not a float",
		func(ctx SpecContext) {
			ic, _, notes := resolve(ctx, staged(ctx, v4.ReadEndpoint{
				Key: "ep",
				Fields: []v4.ReadField{
					{Key: "o", Pointer: "/o", Optional: true, DataType: telem.Int32T},
				},
			}), nil)
			Expect(notes).To(Equal([]string{"endpoints.0.fields.0"}))
			Expect(as[icdv1.IntegerJSONField](jsonFields(ic)[0].Variant).Default).
				To(BeNil())
		},
	)

	DescribeTable("Should not note an optional field that the read never decodes",
		func(ctx SpecContext, fields []v4.ReadField, expected []string) {
			found := map[channel.Key]icdv0.Channel{
				8: {Name: "count", DataType: telem.Int32T},
			}
			_, _, notes := resolve(ctx, staged(ctx, v4.ReadEndpoint{
				Key:    "ep",
				Fields: fields,
			}), found)
			Expect(notes).To(Equal(expected))
		},
		Entry("a disabled field", []v4.ReadField{
			{
				Key:      "o",
				Pointer:  "/o",
				Optional: true,
				Disabled: true,
				DataType: telem.Int32T,
			},
			{Key: "r", Pointer: "/r", DataType: telem.Float64T},
		}, []string(nil)),
		Entry("a field that binds no channel", []v4.ReadField{
			{Key: "a", Channel: 8, Pointer: "/a", DataType: telem.Int32T},
			{
				Key:      "b",
				Channel:  8,
				Pointer:  "/b",
				Optional: true,
				DataType: telem.Int32T,
			},
		}, []string{"endpoints.0.fields.1"}),
	)

	It("Should turn a NaN fill value into a NaN default", func(ctx SpecContext) {
		ic, _, notes := resolve(ctx, staged(ctx, v4.ReadEndpoint{
			Key: "ep",
			Fields: []v4.ReadField{{
				Key:       "f",
				Pointer:   "/f",
				DataType:  telem.Float64T,
				FillValue: new(any("NaN")),
			}},
		}), nil)
		Expect(notes).To(BeEmpty())
		def := as[icdv1.FloatJSONField](jsonFields(ic)[0].Variant).Default
		Expect(def).ToNot(BeNil())
		Expect(math.IsNaN(float64(*def))).To(BeTrue())
	})

	DescribeTable("Should drop an infinite fill value, which no default holds",
		func(ctx SpecContext, fill string) {
			cfg := staged(ctx, v4.ReadEndpoint{
				Key: "ep",
				Fields: []v4.ReadField{{
					Key:       "f",
					Pointer:   "/f",
					DataType:  telem.Float64T,
					FillValue: new(any(fill)),
				}},
			})
			var changes []string
			ic, ok := MustSucceed2(v5.ResolveReadConfig(
				ctx,
				nil,
				channelsOf(nil),
				"Plant",
				&cfg,
				nil,
				func(path, change string) { changes = append(changes, path+": "+change) },
			))
			Expect(ok).To(BeTrue())
			Expect(changes).To(Equal([]string{
				"endpoints.0.fields.0: fill value was dropped: default cannot be infinite",
			}))
			Expect(as[icdv1.FloatJSONField](jsonFields(ic.ICD)[0].Variant).Default).
				To(BeNil())
		},
		Entry("inf", "inf"),
		Entry("Infinity", "Infinity"),
		Entry("-Infinity", "-Infinity"),
	)

	Describe("Read check", func() {
		found := map[channel.Key]icdv0.Channel{
			6:  {Name: "time", DataType: telem.TimestampT, Index: true, IndexKey: 6},
			7:  {Name: "pressure", DataType: telem.Float32T, IndexKey: 6},
			9:  {Name: "time_b", DataType: telem.TimestampT, Index: true, IndexKey: 9},
			10: {Name: "stamp", DataType: telem.TimestampT, IndexKey: 6},
			11: {Name: "level", DataType: telem.Float32T, IndexKey: 9},
			12: {Name: "live", DataType: telem.Float32T, Virtual: true},
			13: {Name: "polled", DataType: telem.Float32T, IndexKey: 14},
			15: {Name: "polled_b", DataType: telem.Float32T, IndexKey: 16},
			17: {Name: "spare", DataType: telem.Float32T, IndexKey: 9},
			18: {Name: "spare_b", DataType: telem.Float32T, IndexKey: 6},
		}
		timeField := func(key string, ch channel.Key) v4.ReadField {
			return v4.ReadField{
				Key:        key,
				Channel:    ch,
				Pointer:    "/" + key,
				DataType:   telem.TimestampT,
				TimeFormat: new(payload.TimeFormatUnixSec),
			}
		}
		pressure := func(key string) v4.ReadField {
			return v4.ReadField{
				Key:      key,
				Channel:  7,
				Pointer:  "/" + key,
				DataType: telem.Float32T,
			}
		}
		// lift resolves endpoints and expects each read to pass the read check.
		lift := func(
			ctx context.Context,
			endpoints ...v4.ReadEndpoint,
		) (icdv1.ICD, v5.ReadConfig, []string) {
			GinkgoHelper()
			ic, cfg, notes := resolve(ctx, staged(ctx, endpoints...), found)
			Expect(check(ctx, ic, cfg, found)).To(Succeed())
			return ic, cfg, notes
		}

		It("Should drop an index that names a disabled field", func(ctx SpecContext) {
			t := timeField("t", 6)
			t.Disabled = true
			_, cfg, notes := lift(ctx, v4.ReadEndpoint{
				Key:    "ep",
				Index:  "t",
				Fields: []v4.ReadField{t, pressure("p")},
			})
			Expect(cfg.Endpoints[0].Messages[0].Time).To(BeNil())
			Expect(notes).To(ContainElement("endpoints.0.index"))
		})

		It("Should drop an index whose field writes no index channel",
			func(ctx SpecContext) {
				_, cfg, notes := lift(ctx, v4.ReadEndpoint{
					Key:    "ep",
					Index:  "p",
					Fields: []v4.ReadField{pressure("p")},
				})
				Expect(cfg.Endpoints[0].Messages[0].Time).To(BeNil())
				Expect(notes).To(ContainElement("endpoints.0.index"))
			},
		)

		It("Should take the index from the field that writes an index channel",
			func(ctx SpecContext) {
				ic, cfg, notes := lift(ctx, v4.ReadEndpoint{
					Key:    "ep",
					Fields: []v4.ReadField{timeField("t", 6), pressure("p")},
				})
				Expect(cfg.Endpoints[0].Messages[0].Time).
					To(HaveValue(Equal(jsonFields(ic)[0].Base().Key)))
				Expect(notes).To(ContainElement("endpoints.0.index"))
			},
		)

		It("Should keep a timestamp field on a data channel as a data field",
			func(ctx SpecContext) {
				ic, cfg, notes := lift(ctx, v4.ReadEndpoint{
					Key:    "ep",
					Fields: []v4.ReadField{timeField("s", 10), timeField("t", 6)},
				})
				Expect(cfg.Endpoints[0].Messages[0].Time).
					To(HaveValue(Equal(jsonFields(ic)[1].Base().Key)))
				Expect(cfg.Endpoints[0].Messages[0].Bindings).To(ContainElement(
					SatisfyAll(
						HaveField("Field", jsonFields(ic)[0].Base().Key),
						HaveField("Channel", channel.Key(10)),
					),
				))
				Expect(notes).To(Equal([]string{"endpoints.0.index"}))
			},
		)

		value := func(key string, ch channel.Key) v4.ReadField {
			return v4.ReadField{
				Key:      key,
				Channel:  ch,
				Pointer:  "/" + key,
				DataType: telem.Float32T,
			}
		}
		// timeOf returns the name of the time field of rm in the first message of ic,
		// or "" for a read that takes the time of arrival.
		timeOf := func(ic icdv1.ICD, rm icdv1.ReadMessage) string {
			if rm.Time == nil {
				return ""
			}
			for _, f := range jsonFields(ic) {
				if f.Base().Key == *rm.Time {
					return f.Base().Name
				}
			}
			return "none of the message"
		}
		bound := func(rm icdv1.ReadMessage) []channel.Key {
			keys := make([]channel.Key, len(rm.Bindings))
			for i, b := range rm.Bindings {
				keys[i] = b.Channel
			}
			return keys
		}
		type reads struct {
			time     string
			channels []channel.Key
		}

		DescribeTable("Should give each read one time",
			func(
				ctx SpecContext,
				index string,
				fields []v4.ReadField,
				want ...reads,
			) {
				resolved, cfg, _ := resolveSplit(ctx, staged(ctx, v4.ReadEndpoint{
					Key: "ep", Index: index, Fields: fields,
				}), found)
				got := make([]reads, 0, 1+len(resolved.Further))
				for _, c := range append([]v5.ReadConfig{cfg}, resolved.Further...) {
					Expect(check(ctx, resolved.ICD, c, found)).To(Succeed())
					Expect(c.Endpoints).To(HaveLen(1))
					ep := c.Endpoints[0]
					Expect(ep.ICD).To(HaveValue(Equal(resolved.ICD.Key)))
					Expect(ep.Messages).To(HaveLen(1))
					rm := ep.Messages[0]
					Expect(resolved.ICD.Messages).To(HaveLen(2))
					Expect(rm.Message).To(Equal(resolved.ICD.Messages[1].Key))
					Expect(ep.Request).To(HaveValue(
						HaveField("Message", resolved.ICD.Messages[0].Key),
					))
					got = append(got, reads{timeOf(resolved.ICD, rm), bound(rm)})
				}
				Expect(got).To(Equal(want))
			},
			Entry("with one time field that the endpoint names",
				"t", []v4.ReadField{timeField("t", 6), value("p", 7)},
				reads{"t", []channel.Key{7}},
			),
			Entry("with no field named and one on an index channel",
				"", []v4.ReadField{value("p", 7), timeField("t", 6)},
				reads{"t", []channel.Key{7}},
			),
			Entry("with no field named and two on index channels, in field order",
				"", []v4.ReadField{
					timeField("u", 9), timeField("t", 6), value("p", 7), value("l", 11),
				},
				reads{"u", []channel.Key{11}},
				reads{"t", []channel.Key{7}},
			),
			Entry("with the named field first",
				"u", []v4.ReadField{
					timeField("t", 6), value("p", 7), timeField("u", 9), value("l", 11),
				},
				reads{"u", []channel.Key{11}},
				reads{"t", []channel.Key{7}},
			),
			Entry("with the time of arrival last",
				"t", []v4.ReadField{
					value("q", 13), timeField("t", 6), value("p", 7),
				},
				reads{"t", []channel.Key{7}},
				reads{"", []channel.Key{13}},
			),
			Entry("with three times",
				"", []v4.ReadField{
					value("q", 13), timeField("t", 6), value("p", 7),
					timeField("u", 9), value("l", 11),
				},
				reads{"t", []channel.Key{7}},
				reads{"u", []channel.Key{11}},
				reads{"", []channel.Key{13}},
			),
			Entry("with two indexes of arrival, which become one",
				"", []v4.ReadField{value("q", 13), value("r", 15)},
				reads{"", []channel.Key{13, 15}},
			),
			Entry("with a time field that times no other field",
				"t", []v4.ReadField{timeField("t", 6), value("q", 13)},
				reads{"", []channel.Key{6, 13}},
			),
			Entry("with only a time field",
				"t", []v4.ReadField{timeField("t", 6)},
				reads{"", []channel.Key{6}},
			),
			Entry("with the named field on an index that times no other field",
				"u", []v4.ReadField{
					timeField("u", 9), timeField("t", 6), value("p", 7), value("q", 13),
				},
				reads{"t", []channel.Key{9, 7}},
				reads{"", []channel.Key{13}},
			),
			Entry("with a channel that has no index in the first read",
				"t", []v4.ReadField{
					value("v", 12), timeField("t", 6), value("p", 7),
					timeField("u", 9), value("l", 11),
				},
				reads{"t", []channel.Key{12, 7}},
				reads{"u", []channel.Key{11}},
			),
		)

		DescribeTable("Should bind no channel that the upgrade removed",
			func(
				ctx SpecContext,
				index string,
				fields []v4.ReadField,
				want ...reads,
			) {
				imported := maps.Clone(found)
				for key, ch := range imported {
					ch.Removed = ch.Index
					imported[key] = ch
				}
				resolved, cfg, _ := resolveSplit(ctx, staged(ctx, v4.ReadEndpoint{
					Key: "ep", Index: index, Fields: fields,
				}), imported)
				got := make([]reads, 0, 1+len(resolved.Further))
				for _, c := range append([]v5.ReadConfig{cfg}, resolved.Further...) {
					Expect(c.Endpoints).To(HaveLen(1))
					Expect(c.Endpoints[0].Messages).To(HaveLen(1))
					rm := c.Endpoints[0].Messages[0]
					got = append(got, reads{timeOf(resolved.ICD, rm), bound(rm)})
				}
				Expect(got).To(Equal(want))
			},
			Entry("beside a field that it timed",
				"t", []v4.ReadField{timeField("t", 6), value("p", 7)},
				reads{"t", []channel.Key{7}},
			),
			Entry("beside a field on another index",
				"t", []v4.ReadField{timeField("t", 6), value("q", 13)},
				reads{"", []channel.Key{0, 13}},
			),
			Entry("alone",
				"t", []v4.ReadField{timeField("t", 6)},
				reads{"", []channel.Key{0}},
			),
			Entry("beside another one, each with a field",
				"u", []v4.ReadField{
					timeField("t", 6), value("p", 7), timeField("u", 9), value("l", 11),
				},
				reads{"u", []channel.Key{11}},
				reads{"t", []channel.Key{7}},
			),
			Entry("beside another one, which timed the only other field",
				"u", []v4.ReadField{
					timeField("u", 9), timeField("t", 6), value("p", 7),
				},
				reads{"t", []channel.Key{0, 7}},
			),
		)

		It("Should put the second time of each endpoint in one config, with the "+
			"settings of the first", func(ctx SpecContext) {
			two := func(key string, t, p, u, l channel.Key) v4.ReadEndpoint {
				return v4.ReadEndpoint{
					Key:     key,
					Method:  v4.MethodGet,
					Path:    "/" + key,
					Headers: []v4.Header{{Name: "X-Unit", Value: key}},
					Index:   "t",
					Fields: []v4.ReadField{
						timeField("t", t), value("p", p),
						timeField("u", u), value("l", l),
					},
				}
			}
			found := map[channel.Key]icdv0.Channel{}
			for i := range channel.Key(4) {
				at := 100 + i*10
				found[at] = icdv0.Channel{DataType: telem.TimestampT, Index: true}
				found[at+1] = icdv0.Channel{DataType: telem.Float32T, IndexKey: at}
			}
			old := staged(
				ctx,
				two("a", 100, 101, 110, 111),
				v4.ReadEndpoint{Key: "b", Method: v4.MethodGet, Path: "/b"},
				two("c", 120, 121, 130, 131),
			)
			old.Key, old.Rate, old.AutoStart = uuid.New(), 5, true
			old.Endpoints[2].Disabled = true
			resolved, cfg, _ := resolveSplit(ctx, old, found)
			Expect(cfg.Key).To(Equal(old.Key))
			Expect(cfg.Endpoints).To(HaveLen(3))
			Expect(resolved.Further).To(HaveLen(1))
			next := resolved.Further[0]
			Expect(next.Key).To(Equal(uuid.Nil()))
			Expect(next.Rate).To(Equal(telem.Rate(5)))
			Expect(next.AutoStart).To(BeTrue())
			Expect(next.Endpoints).To(HaveExactElements(
				SatisfyAll(HaveField("Request", Equal(cfg.Endpoints[0].Request)),
					HaveField("Disabled", BeFalse())),
				SatisfyAll(HaveField("Request", Equal(cfg.Endpoints[2].Request)),
					HaveField("Disabled", BeTrue())),
			))
			Expect(next.Endpoints[0].Request.Bindings).To(HaveLen(1))
			Expect(bound(next.Endpoints[0].Messages[0])).To(Equal([]channel.Key{111}))
			Expect(bound(next.Endpoints[1].Messages[0])).To(Equal([]channel.Key{131}))
		})

		It("Should drop the fill value of each field on an index channel",
			func(ctx SpecContext) {
				t, u := timeField("t", 6), timeField("u", 9)
				t.Optional, t.FillValue = true, new(any(3))
				u.Optional, u.FillValue = true, new(any(4))
				ic, _, notes := lift(ctx, v4.ReadEndpoint{
					Key:    "ep",
					Index:  "u",
					Fields: []v4.ReadField{t, u, value("l", 11)},
				})
				for _, f := range jsonFields(ic)[:2] {
					Expect(as[icdv1.TimestampJSONField](f.Variant).Default).To(BeNil())
				}
				Expect(notes).To(Equal([]string{
					"endpoints.0.fields.0", "endpoints.0.fields.1",
				}))
			},
		)

		It("Should drop the fill value of the time field", func(ctx SpecContext) {
			t := timeField("t", 6)
			t.Optional, t.FillValue = true, new(any(3))
			ic, _, notes := lift(ctx, v4.ReadEndpoint{
				Key:    "ep",
				Index:  "t",
				Fields: []v4.ReadField{t, pressure("p")},
			})
			Expect(as[icdv1.TimestampJSONField](jsonFields(ic)[0].Variant).Default).
				To(BeNil())
			Expect(notes).To(ContainElement("endpoints.0.fields.0"))
		})

		// off returns the channel of each disabled binding of rm.
		off := func(rm icdv1.ReadMessage) []channel.Key {
			keys := make([]channel.Key, len(rm.DisabledBindings))
			for i, b := range rm.DisabledBindings {
				keys[i] = b.Channel
			}
			return keys
		}
		disabled := func(f v4.ReadField) v4.ReadField {
			f.Disabled = true
			return f
		}

		It("Should keep the channel of a disabled field", func(ctx SpecContext) {
			ic, cfg, _ := lift(ctx, v4.ReadEndpoint{
				Key:   "ep",
				Index: "t",
				Fields: []v4.ReadField{
					timeField("t", 6), pressure("p"), disabled(value("s", 18)),
				},
			})
			rm := cfg.Endpoints[0].Messages[0]
			Expect(bound(rm)).ToNot(ContainElement(channel.Key(18)))
			Expect(rm.DisabledBindings).To(HaveExactElements(SatisfyAll(
				HaveField("Field", jsonFields(ic)[2].Base().Key),
				HaveField("Channel", channel.Key(18)),
			)))
		})

		It("Should give a disabled field on an index of its own to the first read, "+
			"with a note", func(ctx SpecContext) {
			_, cfg, notes := lift(ctx, v4.ReadEndpoint{
				Key:   "ep",
				Index: "t",
				Fields: []v4.ReadField{
					timeField("t", 6), pressure("p"), disabled(value("s", 13)),
				},
			})
			Expect(off(cfg.Endpoints[0].Messages[0])).To(Equal([]channel.Key{13}))
			Expect(notes).To(ContainElement("endpoints.0.fields.2"))
		})

		It("Should not note a disabled field of a read with no time field", func(
			ctx SpecContext,
		) {
			_, cfg, notes := lift(ctx, v4.ReadEndpoint{
				Key:    "ep",
				Fields: []v4.ReadField{value("a", 13), disabled(value("s", 15))},
			})
			Expect(cfg.Endpoints[0].Messages[0].Time).To(BeNil())
			Expect(off(cfg.Endpoints[0].Messages[0])).To(Equal([]channel.Key{15}))
			Expect(notes).To(BeEmpty())
		})

		It("Should give a disabled field to the further read that its index times",
			func(ctx SpecContext) {
				resolved, cfg, _ := resolveSplit(ctx, staged(ctx, v4.ReadEndpoint{
					Key:   "ep",
					Index: "t",
					Fields: []v4.ReadField{
						timeField("t", 6),
						timeField("u", 9),
						pressure("p"),
						value("a", 11),
						disabled(value("s", 17)),
					},
				}), found)
				Expect(off(cfg.Endpoints[0].Messages[0])).To(BeEmpty())
				Expect(resolved.Further).To(HaveLen(1))
				Expect(off(resolved.Further[0].Endpoints[0].Messages[0])).
					To(Equal([]channel.Key{17}))
			},
		)

		It("Should accept a disabled field on the channel of an enabled field", func(
			ctx SpecContext,
		) {
			_, cfg, _ := lift(ctx, v4.ReadEndpoint{
				Key:    "ep",
				Fields: []v4.ReadField{pressure("p"), disabled(pressure("q"))},
			})
			Expect(bound(cfg.Endpoints[0].Messages[0])).To(Equal([]channel.Key{7}))
			Expect(off(cfg.Endpoints[0].Messages[0])).To(Equal([]channel.Key{7}))
		})

		It("Should disable an endpoint whose fields are all disabled",
			func(ctx SpecContext) {
				p := pressure("p")
				p.Disabled = true
				_, cfg, notes := lift(ctx, v4.ReadEndpoint{
					Key:    "ep",
					Fields: []v4.ReadField{p},
				})
				Expect(cfg.Endpoints[0].Disabled).To(BeTrue())
				Expect(cfg.Endpoints[0].Messages).To(HaveLen(1))
				Expect(cfg.Endpoints[0].Messages[0].Bindings).To(BeEmpty())
				Expect(notes).To(Equal([]string{"endpoints.0"}))
			},
		)

		It("Should keep an endpoint enabled when its only field has no channel",
			func(ctx SpecContext) {
				p := pressure("p")
				p.Channel = 99
				_, cfg, _ := resolve(ctx, staged(ctx, v4.ReadEndpoint{
					Key:    "ep",
					Fields: []v4.ReadField{p},
				}), found)
				Expect(cfg.Endpoints[0].Disabled).To(BeFalse())
				Expect(cfg.Endpoints[0].Messages[0].Bindings).
					To(HaveExactElements(HaveField("Channel", channel.Key(0))))
			},
		)

		It(
			"Should keep an endpoint enabled when an earlier field writes its only channel",
			func(ctx SpecContext) {
				_, cfg, _ := lift(
					ctx,
					v4.ReadEndpoint{Key: "a", Fields: []v4.ReadField{pressure("p")}},
					v4.ReadEndpoint{Key: "b", Fields: []v4.ReadField{pressure("p")}},
				)
				Expect(cfg.Endpoints[1].Disabled).To(BeFalse())
				Expect(cfg.Endpoints[1].Messages[0].Bindings).To(BeEmpty())
			},
		)

		It("Should not note an endpoint that is already disabled",
			func(ctx SpecContext) {
				p := pressure("p")
				p.Disabled = true
				cfg := staged(
					ctx,
					v4.ReadEndpoint{Key: "ep", Fields: []v4.ReadField{p}},
				)
				cfg.Endpoints[0].Disabled = true
				_, cfg, notes := resolve(ctx, cfg, found)
				Expect(cfg.Endpoints[0].Disabled).To(BeTrue())
				Expect(notes).To(BeEmpty())
			},
		)

		It("Should bind a channel only from the first field that writes it",
			func(ctx SpecContext) {
				_, cfg, notes := lift(
					ctx,
					v4.ReadEndpoint{
						Key:    "a",
						Fields: []v4.ReadField{pressure("p"), pressure("q")},
					},
					v4.ReadEndpoint{Key: "b", Fields: []v4.ReadField{pressure("p")}},
				)
				Expect(cfg.Endpoints[0].Messages[0].Bindings).To(HaveLen(1))
				Expect(cfg.Endpoints[1].Messages[0].Bindings).To(BeEmpty())
				Expect(notes).To(ContainElements(
					"endpoints.0.fields.1",
					"endpoints.1.fields.0",
				))
			},
		)
	})

	It("Should fail when a staged endpoint is not an endpoint of the config",
		func(ctx SpecContext) {
			cfg := staged(ctx, v4.ReadEndpoint{Key: "ep"})
			cfg.Endpoints = nil
			Expect(
				v5.ResolveReadConfig(ctx, nil, nil, "Plant", &cfg, nil, nil),
			).Error().
				To(MatchError("staged endpoint ep is not an endpoint of the config"))
		},
	)
})

var _ = Describe("NoteLift", func() {
	It("Should log each change with the config and the field", func() {
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		key := uuid.New()
		v5.NoteLift(alamos.New("test", alamos.WithLogger(logger)), key)(
			"endpoints.0.fields.1",
			"fill value was dropped",
		)
		entries := logs.FilterMessage("changed an HTTP read field to v5").All()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].ContextMap()).To(Equal(map[string]any{
			"config": key.String(),
			"field":  "endpoints.0.fields.1",
			"change": "fill value was dropped",
		}))
	})
})
