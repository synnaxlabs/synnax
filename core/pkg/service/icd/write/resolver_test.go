// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"context"
	"math"
	"slices"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const modeKey channel.Key = 3

var (
	gain = icd.BinaryField{Variant: icd.FloatBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "gain", Scale: 1},
			BitLength: 32,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
	}}
	unit = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "unit", Scale: 1},
			StartBit:  32,
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
		Default: new(payload.Unsigned(1)),
	}}
	stuck = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "stuck"},
			StartBit:  40,
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
		Default: new(payload.Unsigned(0)),
	}}
	counts = icd.Message{
		Key:  uuid.New(),
		Name: "Counts",
		Payload: icd.Payload{Variant: icd.BinaryPayload{
			Fields: []icd.BinaryField{gain, unit, stuck},
		}},
	}
	volts = textField("volts", 0, nil)
	trim  = textField("trim", 1, new(payload.Float(0)))
	line  = icd.Message{
		Key:  uuid.New(),
		Name: "Line",
		Payload: icd.Payload{Variant: icd.TextPayload{
			Delimiter: ",",
			Fields:    []icd.TextField{volts, trim},
		}},
	}
	blank = icd.Message{
		Key:     uuid.New(),
		Name:    "Blank",
		Payload: icd.Payload{Variant: icd.TextPayload{Delimiter: ","}},
	}
)

// beacon names itself with kind, which also selects its reading.
var (
	kind = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "kind", Scale: 1},
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
	}}
	multiplexedBy = func(name string, value int32) icd.BinaryField {
		return icd.BinaryField{Variant: icd.UnsignedBinaryField{
			BinaryBaseField: icd.BinaryBaseField{
				BaseField:       icd.BaseField{Key: uuid.New(), Name: name, Scale: 1},
				StartBit:        8,
				BitLength:       8,
				ByteOrder:       icd.ByteOrderLittleEndian,
				Multiplexor:     new(kind.Base().Key),
				MultiplexValues: []int32{value},
			},
		}}
	}
	reading = multiplexedBy("reading", 7)
	spare   = multiplexedBy("spare", 8)
	beacon  = icd.Message{
		Key:  uuid.New(),
		Name: "Beacon",
		Payload: icd.Payload{Variant: icd.BinaryPayload{
			Fields: []icd.BinaryField{kind, reading, spare},
			Identifier: &icd.Identifier{Variant: icd.FieldIdentifier{
				Field: kind.Base().Key,
				Value: icd.RawValue{Variant: icd.IntegerRawValue{Value: 7}},
			}},
		}},
	}
)

// actuator sends an opening or a rate, as its selector picks, and names itself with
// id.
var (
	actuatorID = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "id", Scale: 1},
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
	}}
	selector = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "selector", Scale: 1},
			StartBit:  8,
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
	}}
	opening = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField:       icd.BaseField{Key: uuid.New(), Name: "opening", Scale: 1},
			StartBit:        16,
			BitLength:       8,
			ByteOrder:       icd.ByteOrderLittleEndian,
			Multiplexor:     new(selector.Base().Key),
			MultiplexValues: []int32{0},
		},
	}}
	rate = icd.BinaryField{Variant: icd.FloatBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{
				Key: uuid.New(), Name: "rate", Scale: 2, Max: new(100.0),
			},
			StartBit:        16,
			BitLength:       32,
			ByteOrder:       icd.ByteOrderLittleEndian,
			Multiplexor:     new(selector.Base().Key),
			MultiplexValues: []int32{1},
		},
	}}
	actuator = icd.Message{
		Key:  uuid.New(),
		Name: "Actuator",
		Payload: icd.Payload{Variant: icd.BinaryPayload{
			Fields: []icd.BinaryField{actuatorID, selector, opening, rate},
			Identifier: &icd.Identifier{Variant: icd.FieldIdentifier{
				Field: actuatorID.Base().Key,
				Value: icd.RawValue{Variant: icd.UnsignedRawValue{Value: 7}},
			}},
		}},
	}
)

// unheldKey is the key of a channel that the channel lookup does not find.
const unheldKey channel.Key = 9

func textField(name string, position uint32, fallback *payload.Float) icd.TextField {
	return icd.TextField{Variant: icd.DelimitedTextField{
		TextBaseField: icd.TextBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: name, Scale: 1},
			Default:   fallback,
		},
		Position: position,
	}}
}

// framed returns w as a write that frames its message on a byte stream.
func framed(w write.Write) write.Write {
	w.Framed = true
	return w
}

// writeAt returns the write of wm of the ICD with key, at targets.i.message of a
// config.
func writeAt(i int, key icd.Key, wm icd.WriteMessage) write.Write {
	return write.Write{
		Path:    []string{"targets", strconv.Itoa(i), "message"},
		ICD:     key,
		Message: wm,
	}
}

// requestOf returns wm of the ICD with key as a request at entries.0.requests.0.message
// of a config.
func requestOf(key icd.Key, wm icd.WriteMessage) write.Write {
	return write.Write{
		Path:    []string{"entries", "0", "requests", "0", "message"},
		ICD:     key,
		Message: wm,
		Request: true,
	}
}

var _ = Describe("ToTopic", func() {
	message := icd.WriteMessage{Message: uuid.New()}

	It("Should return the write of a target at its place in the config", func() {
		key := uuid.New()
		Expect(write.ToTopic(2, "plant/x", key, message)).To(Equal(write.Write{
			Path:    []string{"targets", "2", "message"},
			Name:    "target plant/x",
			ICD:     key,
			Message: message,
		}))
	})

	It("Should give no name to the write of a target with no topic", func() {
		Expect(write.ToTopic(0, "", uuid.New(), message).Name).To(BeEmpty())
	})
})

var _ = Describe("Resolver", func() {
	var (
		resolver write.Resolver
		// held holds the channels that the channel lookup finds.
		held map[channel.Key]icdv0.Channel
		// asked holds the keys of each channel lookup.
		asked [][]channel.Key
	)
	BeforeEach(func() {
		held = map[channel.Key]icdv0.Channel{
			valueKey: {Name: "value", DataType: telem.Float64T},
		}
		asked = nil
		resolver = write.NewResolver(icdSvc, func(
			_ context.Context,
			_ gorp.Snapshot,
			keys []channel.Key,
		) (map[channel.Key]icdv0.Channel, error) {
			asked = append(asked, keys)
			return held, nil
		})
	})

	Describe("Check", func() {
		given := plant
		given.Key = uuid.New()
		given.Messages = append(
			slices.Clone(plant.Messages),
			counts,
			line,
			blank,
			actuator,
			beacon,
		)
		// unsent sends Setpoint with a fixed temp, so it puts no field on a channel.
		unsent := writeOf(setpoint, fixed(temp, icd.FloatWriteValue{Value: 5}))
		// check checks writes with given as the only ICD that the caller holds.
		check := func(ctx context.Context, writes ...write.Write) error {
			GinkgoHelper()
			return resolver.Check(
				ctx,
				db,
				writes,
				map[icd.Key]icd.ICD{given.Key: given},
				nil,
				nil,
			)
		}

		It("Should accept writes whose messages build", func(ctx SpecContext) {
			Expect(check(
				ctx,
				writeAt(0, given.Key, writeOf(setpoint, bind(temp))),
				writeAt(
					1,
					given.Key,
					writeOf(tagged, channelOf(id.Base().Key, modeKey, nil)),
				),
			)).To(Succeed())
		})

		It("Should return the error of the first write that does not build, at the "+
			"path of its message", func(ctx SpecContext) {
			Expect(check(
				ctx,
				writeAt(0, given.Key, writeOf(setpoint, bind(temp))),
				writeAt(1, given.Key, unsent),
				writeAt(2, given.Key, unsent),
			)).To(MatchError(
				`targets.1.message.message: message "Setpoint" has no field on a channel`,
			))
		})

		It("Should go on past the errors of a write when keep goes on past them",
			func(ctx SpecContext) {
				Expect(resolver.Check(
					ctx,
					db,
					[]write.Write{
						writeAt(0, given.Key, unsent),
						writeAt(1, given.Key, unsent),
					},
					map[icd.Key]icd.ICD{given.Key: given},
					nil,
					testutil.KeepAt("targets.0."),
				)).To(MatchError(`targets.1.message.message: message "Setpoint" has ` +
					"no field on a channel"))
			},
		)

		Describe("A request", func() {
			It("Should accept a request that gives each field with no default a value",
				func(ctx SpecContext) {
					Expect(check(ctx, requestOf(given.Key,
						writeOf(setpoint, fixed(temp, icd.FloatWriteValue{Value: 5})),
					))).To(Succeed())
				},
			)

			It("Should accept a request with no bindings of a message that needs none",
				func(ctx SpecContext) {
					Expect(check(ctx, requestOf(given.Key, writeOf(ping)))).
						To(Succeed())
				},
			)

			It("Should refuse a request that puts a field on a channel", func(
				ctx SpecContext,
			) {
				Expect(check(ctx, requestOf(given.Key,
					writeOf(setpoint, bind(temp)),
				))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						"entries.0.requests.0.message.bindings.0: field temp of "+
							"a request takes a value, not a channel",
					),
				))
			})

			It("Should refuse a request that leaves a field with no value and no "+
				"default", func(ctx SpecContext) {
				Expect(check(ctx, requestOf(given.Key, writeOf(setpoint)))).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError("entries.0.requests.0.message.bindings."+
							temp.Base().Key.String()+": message Setpoint: field temp "+
							"needs a value or a default"),
					))
			})

			It("Should refuse a value that does not fit its field", func(
				ctx SpecContext,
			) {
				Expect(check(ctx, requestOf(given.Key,
					writeOf(
						setpoint,
						fixed(temp, icd.FloatWriteValue{Value: 5}),
						fixed(mode, icd.FloatWriteValue{Value: 1}),
					),
				))).To(MatchError("entries.0.requests.0.message.bindings.1.value: " +
					"field mode of kind string needs a value of its kind"))
			})

			It("Should refuse a message that the ICD lacks", func(ctx SpecContext) {
				Expect(
					check(ctx, requestOf(given.Key, writeOf(jsonMessage("Gone")))),
				).
					To(MatchError(`entries.0.requests.0.message.message: the ICD ` +
						given.Name + ` does not have the message`))
			})
		})

		Describe("An HTTP write", func() {
			unit := icd.HTTPParameter{
				Key:      uuid.New(),
				Name:     "unit",
				Location: icd.HTTPParameterLocationPath,
			}
			token := icd.HTTPParameter{
				Key:      uuid.New(),
				Name:     "X-Key",
				Location: icd.HTTPParameterLocationHeader,
				Default:  new("abc"),
			}
			// command returns a message that sends temp in a PUT request to path with
			// params.
			command := func(path string, params ...icd.HTTPParameter) icd.Message {
				m := jsonMessage("Command", temp)
				m.HTTP = &icd.HTTPRequest{
					Method:     xhttp.MethodPut,
					Path:       path,
					Parameters: params,
				}
				return m
			}
			// checkHTTP checks the write of wm, a write of m, in an HTTP task when
			// http is true.
			checkHTTP := func(
				ctx context.Context,
				m icd.Message,
				wm icd.WriteMessage,
				http bool,
			) error {
				ic := icd.ICD{Key: uuid.New(), Name: "API", Messages: []icd.Message{m}}
				return resolver.Check(
					ctx,
					db,
					[]write.Write{{
						Path:    []string{"endpoints", "0", "message"},
						ICD:     ic.Key,
						Message: wm,
						HTTP:    http,
					}},
					map[icd.Key]icd.ICD{ic.Key: ic},
					nil,
					nil,
				)
			}
			str := func(v string) icd.WriteValueVariant {
				return icd.StringWriteValue{Value: v}
			}
			cmd := command("/units/{unit}", unit, token)

			It("Should accept a value for each open parameter", func(ctx SpecContext) {
				Expect(checkHTTP(
					ctx,
					cmd,
					writeOf(cmd, bind(temp), valueOf(unit.Key, str("pump 1"))),
					true,
				)).To(Succeed())
			})

			DescribeTable("Should accept a header or a query parameter with no value "+
				"and no default, which the request does not send",
				func(ctx SpecContext, l icd.HTTPParameterLocation) {
					open := icd.HTTPParameter{Key: uuid.New(), Name: "X-A", Location: l}
					m := command("/units/{unit}", unit, open)
					Expect(checkHTTP(
						ctx,
						m,
						writeOf(m, bind(temp), valueOf(unit.Key, str("pump-1"))),
						true,
					)).To(Succeed())
				},
				Entry("a header", icd.HTTPParameterLocationHeader),
				Entry("a query parameter", icd.HTTPParameterLocationQuery),
			)

			DescribeTable("Should refuse a request or a parameter value at its path",
				func(
					ctx SpecContext,
					m icd.Message,
					bindings []icd.WriteBinding,
					expected string,
				) {
					Expect(checkHTTP(ctx, m, writeOf(m, bindings...), true)).
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError("endpoints.0.message."+expected),
						))
				},
				Entry("a message with no HTTP request",
					jsonMessage("Command", temp),
					[]icd.WriteBinding{bind(temp)},
					"message: message Command has no HTTP request",
				),
				Entry("a path with a query",
					command("/units?all=1"),
					[]icd.WriteBinding{bind(temp)},
					"message: message Command: path must not hold a query, a "+
						"fragment, or whitespace",
				),
				Entry("a parameter with no name",
					command("/units", icd.HTTPParameter{
						Key:      uuid.New(),
						Location: icd.HTTPParameterLocationQuery,
						Default:  new("1"),
					}),
					[]icd.WriteBinding{bind(temp)},
					"message: message Command: a parameter has no name",
				),
				Entry("a header name that is not a token",
					command("/units", icd.HTTPParameter{
						Key:      uuid.New(),
						Name:     "X Key",
						Location: icd.HTTPParameterLocationHeader,
						Default:  new("1"),
					}),
					[]icd.WriteBinding{bind(temp)},
					`message: message Command: header name "X Key" must be a `+
						"token, with no spaces or separators",
				),
				Entry("two headers of one name",
					command(
						"/units",
						icd.HTTPParameter{
							Key:      uuid.New(),
							Name:     "X-A",
							Location: icd.HTTPParameterLocationHeader,
							Default:  new("1"),
						},
						icd.HTTPParameter{
							Key:      uuid.New(),
							Name:     "X-A",
							Location: icd.HTTPParameterLocationHeader,
							Default:  new("2"),
						},
					),
					[]icd.WriteBinding{bind(temp)},
					`message: message Command: duplicate header "X-A"`,
				),
				Entry("a path parameter that the path does not hold",
					command("/units", icd.HTTPParameter{
						Key:      uuid.New(),
						Name:     "unit",
						Location: icd.HTTPParameterLocationPath,
						Default:  new("pump-1"),
					}),
					[]icd.WriteBinding{bind(temp)},
					"message: message Command: the path does not hold {unit}",
				),
				Entry("a name in the path that names no path parameter",
					command("/units/{unit}"),
					[]icd.WriteBinding{bind(temp)},
					"message: message Command: {unit} names no path parameter",
				),
				Entry("an empty default of a header",
					command("/units", icd.HTTPParameter{
						Key:      uuid.New(),
						Name:     "X-A",
						Location: icd.HTTPParameterLocationHeader,
						Default:  new(""),
					}),
					[]icd.WriteBinding{bind(temp)},
					"message: message Command: default: header X-A needs a value "+
						"that is not empty",
				),
				Entry("a path parameter with no value and no default",
					cmd,
					[]icd.WriteBinding{bind(temp)},
					"bindings."+unit.Key.String()+": message Command: path "+
						"parameter unit needs a value or a default",
				),
				Entry("a channel on a parameter",
					cmd,
					[]icd.WriteBinding{bind(temp), channelOf(unit.Key, valueKey, nil)},
					"bindings.1: path parameter unit takes a value, not a channel",
				),
				Entry("two values of a parameter",
					cmd,
					[]icd.WriteBinding{
						bind(temp),
						valueOf(unit.Key, str("a")),
						valueOf(unit.Key, str("b")),
					},
					"bindings.1.field: path parameter unit has more than one binding",
				),
				Entry("a value that is not a string",
					cmd,
					[]icd.WriteBinding{
						bind(temp),
						valueOf(unit.Key, icd.FloatWriteValue{Value: 1}),
					},
					"bindings.1.value: path parameter unit needs a string value",
				),
				Entry("an empty value of a path parameter",
					cmd,
					[]icd.WriteBinding{bind(temp), valueOf(unit.Key, str(""))},
					"bindings.1.value: path parameter unit needs a value that is "+
						"not empty",
				),
				Entry("a path parameter value that is a dot segment",
					cmd,
					[]icd.WriteBinding{bind(temp), valueOf(unit.Key, str(".."))},
					`bindings.1.value: path parameter value ".." is a dot segment, `+
						"which the path drops",
				),
				Entry("a header value with a line break",
					cmd,
					[]icd.WriteBinding{
						bind(temp),
						valueOf(unit.Key, str("a")),
						valueOf(token.Key, str("a\nb")),
					},
					"bindings.2.value: header value must not hold a control "+
						"character other than a space or a tab",
				),
			)

			It("Should refuse a value of a parameter in a write that is not HTTP",
				func(ctx SpecContext) {
					Expect(checkHTTP(
						ctx,
						cmd,
						writeOf(cmd, bind(temp), valueOf(unit.Key, str("a"))),
						false,
					)).To(MatchError("endpoints.0.message.bindings.1.field: path " +
						"parameter unit of message Command takes a value only in an " +
						"HTTP task"))
				},
			)

			It("Should give the index of each binding of the payload in its error, "+
				"after a binding of a parameter", func(ctx SpecContext) {
				m := cmd
				m.Payload = icd.Payload{Variant: icd.JSONPayload{
					Fields: []icd.JSONField{temp, limit},
				}}
				Expect(checkHTTP(
					ctx,
					m,
					writeOf(
						m,
						valueOf(unit.Key, str("a")),
						bind(temp),
						valueOf(limit.Base().Key, str("high")),
					),
					true,
				)).To(MatchError("endpoints.0.message.bindings.2.value: field limit " +
					"of kind float needs a value of its kind"))
			})
		})

		Describe("A field with a zero scale", func() {
			flat := withScale(
				jsonField("flat", icd.FloatJSONField{Default: new(payload.Float(3))}),
				0,
				0,
			)
			valve := jsonMessage("Valve", temp, flat)
			valves := icd.ICD{
				Key: uuid.New(), Name: "Valves", Messages: []icd.Message{valve},
			}
			checkValve := func(ctx context.Context, wm icd.WriteMessage) error {
				GinkgoHelper()
				return resolver.Check(
					ctx,
					db,
					[]write.Write{writeAt(0, valves.Key, wm)},
					map[icd.Key]icd.ICD{valves.Key: valves},
					nil,
					nil,
				)
			}

			It("Should refuse a write that binds it", func(ctx SpecContext) {
				wm := writeOf(valve, bind(temp), bind(flat))
				Expect(checkValve(ctx, wm)).To(MatchError(
					"targets.0.message.bindings.1: message Valve: field flat: " +
						"scale must be non-zero: validation error",
				))
			})

			It("Should accept a write that leaves it to its default", func(
				ctx SpecContext,
			) {
				Expect(checkValve(ctx, writeOf(valve, bind(temp)))).To(Succeed())
			})
		})

		It("Should take the data type of each channel that the lookup finds", func(
			ctx SpecContext,
		) {
			w := writeAt(0, given.Key, writeOf(
				setpoint, bind(temp), channelOf(mode.Base().Key, modeKey, nil),
			))
			Expect(check(ctx, w)).To(Succeed())
			held[modeKey] = icdv0.Channel{Name: "mode", DataType: telem.Float64T}
			Expect(check(ctx, w)).To(MatchError(
				"targets.0.message.bindings.1: message Setpoint: field mode: cannot write " +
					"float64 " +
					"channels to string fields: validation error",
			))
		})

		// scaled returns f with scale and offset.
		scaled := func(f icd.JSONField, scale, offset float64) icd.JSONField {
			b := f.Base()
			b.Scale, b.Offset = scale, offset
			f.SetBase(b)
			return f
		}

		It("Should refuse a field that is enabled and disabled at its path", func(
			ctx SpecContext,
		) {
			wm := writeOf(setpoint, bind(temp))
			wm.DisabledBindings = []icd.WriteBinding{bind(temp)}
			Expect(check(ctx, writeAt(0, given.Key, wm))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"targets.0.message.disabled_bindings.0.field: field temp is "+
						"enabled and disabled at the same time",
				),
			))
		})

		DescribeTable("Should give a binding whose channel the lookup does not find "+
			"its own data type, or else one from its field",
			func(
				ctx SpecContext,
				f icd.JSONField,
				dt *telem.DataType,
				matcher types.GomegaMatcher,
			) {
				m := jsonMessage("Command", f)
				ic := icd.ICD{
					Key:      uuid.New(),
					Name:     "Plant",
					Messages: []icd.Message{m},
				}
				w := writeAt(
					0,
					ic.Key,
					writeOf(m, channelOf(f.Base().Key, modeKey, dt)),
				)
				Expect(resolver.Check(ctx, db, []write.Write{w}, map[icd.Key]icd.ICD{
					ic.Key: ic,
				}, nil, nil)).To(matcher)
			},
			Entry(
				"its own data type",
				jsonField("mode", icd.StringJSONField{}),
				new(telem.Int32T),
				MatchError(
					"targets.0.message.bindings.0: message Command: field mode: cannot "+
						"write "+
						"int32 channels to string fields: validation error",
				),
			),
			Entry("the default of its field's kind",
				jsonField("id", icd.UUIDJSONField{}),
				nil,
				Succeed(),
			),
			Entry("float64 for a scaled field",
				scaled(jsonField("raw", icd.IntegerJSONField{}), 0.5, 0),
				nil,
				Succeed(),
			),
			Entry("float64 for an offset field",
				scaled(jsonField("raw", icd.IntegerJSONField{}), 1, 4),
				nil,
				Succeed(),
			),
		)

		DescribeTable("Should accept writes of binary and text messages", func(
			ctx SpecContext,
			frame func(write.Write) write.Write,
		) {
			Expect(check(
				ctx,
				frame(writeAt(0, given.Key, writeOf(
					counts,
					channelOf(gain.Base().Key, valueKey, nil),
					valueOf(unit.Base().Key, icd.UnsignedWriteValue{Value: 2}),
				))),
				frame(writeAt(1, given.Key, writeOf(
					line, channelOf(volts.Base().Key, valueKey, nil),
				))),
			)).To(Succeed())
		},
			Entry("framed", framed),
			Entry("not framed", func(w write.Write) write.Write { return w }),
		)

		It("Should not ask a binding of the identifier or of a field that a fixed "+
			"multiplexor never selects", func(ctx SpecContext) {
			Expect(check(ctx, framed(writeAt(0, given.Key, writeOf(
				actuator,
				channelOf(opening.Base().Key, valueKey, nil),
				valueOf(selector.Base().Key, icd.UnsignedWriteValue{Value: 0}),
			))))).To(Succeed())
		})

		It("Should ask a binding of the field that the identifier value selects", func(
			ctx SpecContext,
		) {
			Expect(check(ctx, framed(writeAt(0, given.Key, writeOf(
				beacon, channelOf(reading.Base().Key, valueKey, nil),
			))))).To(Succeed())
		})

		It("Should take the data type of a framed binding from the channel that the "+
			"lookup finds", func(ctx SpecContext) {
			held[modeKey] = icdv0.Channel{Name: "mode", DataType: telem.StringT}
			Expect(check(ctx, framed(writeAt(0, given.Key, writeOf(
				counts, channelOf(gain.Base().Key, modeKey, new(telem.Float64T)),
			))))).To(MatchError(
				"targets.0.message.bindings.0: message Counts: field gain: cannot write " +
					"string " +
					"channels to float fields: validation error",
			))
		})

		It("Should build the encoder of a framed write of a JSON message", func(
			ctx SpecContext,
		) {
			held[modeKey] = icdv0.Channel{Name: "mode", DataType: telem.Float64T}
			w := framed(writeAt(0, given.Key, writeOf(
				setpoint, bind(temp), channelOf(mode.Base().Key, modeKey, nil),
			)))
			Expect(check(ctx, w)).To(MatchError(
				"targets.0.message.bindings.1: message Setpoint: field mode: cannot write " +
					"float64 " +
					"channels to string fields: validation error",
			))
		})

		DescribeTable("Should refuse a write of a binary or text message at the path "+
			"of the problem",
			func(ctx SpecContext, wm icd.WriteMessage, expected string) {
				Expect(check(ctx, writeAt(0, given.Key, wm))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(expected),
				))
			},
			Entry("no channel binding",
				writeOf(counts, valueOf(unit.Base().Key, icd.UnsignedWriteValue{})),
				`targets.0.message.message: message "Counts" has no field on a channel`,
			),
			Entry("a value of another kind than its field",
				writeOf(
					counts,
					channelOf(gain.Base().Key, valueKey, nil),
					valueOf(unit.Base().Key, icd.FloatWriteValue{Value: 2}),
				),
				"targets.0.message.bindings.1.value: field unit of kind unsigned "+
					"needs a value of its kind",
			),
			Entry(
				"a field with no binding and no default",
				writeOf(line, channelOf(trim.Base().Key, valueKey, nil)),
				"targets.0.message.bindings."+volts.Base().Key.String()+": message Line: "+
					"field volts: needs a channel or a "+
					"default: validation error",
			),
			Entry(
				"a channel on a field with a zero scale",
				writeOf(
					counts,
					channelOf(gain.Base().Key, valueKey, nil),
					channelOf(stuck.Base().Key, valueKey, nil),
				),
				"targets.0.message.bindings.1: message Counts: field stuck: scale must "+
					"be "+
					"non-zero: validation error",
			),
			Entry(
				"a channel data type that cannot write its field",
				writeOf(
					line,
					channelOf(volts.Base().Key, unheldKey, new(telem.StringT)),
				),
				"targets.0.message.bindings.0: message Line: field volts: cannot write "+
					"string "+
					"channels to float fields: validation error",
			),
			Entry("a channel that is not a float on a scaled field",
				writeOf(
					actuator,
					valueOf(selector.Base().Key, icd.UnsignedWriteValue{Value: 1}),
					channelOf(rate.Base().Key, unheldKey, new(telem.Int32T)),
				),
				"targets.0.message.bindings.1: message Actuator: field rate: a scaled "+
					"field "+
					"requires a float channel, not int32: validation error",
			),
			Entry("a value that the bits of its field cannot hold",
				writeOf(
					counts,
					channelOf(gain.Base().Key, valueKey, nil),
					valueOf(unit.Base().Key, icd.UnsignedWriteValue{Value: 300}),
				),
				"targets.0.message.bindings.1.value: field unit: 300 does not fit "+
					"the field: validation error",
			),
			Entry("an infinite value",
				writeOf(
					line,
					channelOf(volts.Base().Key, valueKey, nil),
					valueOf(trim.Base().Key, icd.FloatWriteValue{
						Value: payload.Float(math.Inf(1)),
					}),
				),
				"targets.0.message.bindings.1.value: field trim: cannot be "+
					"infinite: validation error",
			),
			Entry("a value that decodes outside the min and max of its field",
				writeOf(
					actuator,
					channelOf(selector.Base().Key, valueKey, nil),
					valueOf(rate.Base().Key, icd.FloatWriteValue{Value: 60}),
				),
				"targets.0.message.bindings.1.value: field rate: 60 decodes to 120, "+
					"which is above the max 100: validation error",
			),
			Entry("a value for the field that holds the identifier",
				writeOf(
					actuator,
					channelOf(selector.Base().Key, valueKey, nil),
					valueOf(actuatorID.Base().Key, icd.UnsignedWriteValue{Value: 7}),
				),
				"targets.0.message.bindings.1.field: field id holds the identifier, "+
					"so it takes no value",
			),
			Entry(
				"a channel on a field that a fixed multiplexor never selects",
				writeOf(
					actuator,
					valueOf(selector.Base().Key, icd.UnsignedWriteValue{Value: 1}),
					channelOf(opening.Base().Key, valueKey, nil),
				),
				"targets.0.message.bindings.1: message Actuator: field opening takes a "+
					"channel, "+
					"but multiplexor selector never selects it: validation error",
			),
			Entry("a channel on a field that the identifier value never selects",
				writeOf(
					beacon,
					channelOf(reading.Base().Key, valueKey, nil),
					channelOf(spare.Base().Key, valueKey, nil),
				),
				"targets.0.message.bindings.1: message Beacon: field spare takes a "+
					"channel, but "+
					"multiplexor kind never selects it: validation error",
			),
			Entry("no binding or default for a field that a multiplexor set by a "+
				"channel can select",
				writeOf(
					actuator,
					channelOf(selector.Base().Key, valueKey, nil),
					channelOf(opening.Base().Key, valueKey, nil),
				),
				"targets.0.message.bindings."+rate.Base().Key.String()+": message "+
					"Actuator: field rate: needs a channel or "+
					"a default: validation error",
			),
		)

		It("Should name the write in the error of a message that the ICD lacks",
			func(ctx SpecContext) {
				w := writeAt(0, given.Key, icd.WriteMessage{Message: uuid.New()})
				w.Name = "target plant/x"
				Expect(check(ctx, w)).To(MatchError(
					"targets.0.message.message: target plant/x: the ICD Plant does " +
						"not have the message",
				))
			},
		)

		It("Should retrieve an ICD that the given ICDs lack", func(ctx SpecContext) {
			stored := icd.ICD{Name: "Stored", Messages: []icd.Message{tagged}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &stored)
			})).To(Succeed())
			Expect(check(ctx, writeAt(0, stored.Key, writeOf(setpoint, bind(temp))))).
				To(MatchError(
					"targets.0.message.message: the ICD Stored does not have the message",
				))
		})

		It("Should skip a write whose ICD does not exist", func(ctx SpecContext) {
			Expect(check(ctx, writeAt(0, uuid.New(), writeOf(tagged)))).To(Succeed())
		})

		DescribeTable(
			"Should skip a write with no bindings, so a draft of its message saves",
			func(ctx SpecContext, m icd.Message) {
				Expect(check(ctx, writeAt(0, given.Key, writeOf(m)))).To(Succeed())
			},
			Entry("JSON with no fields", empty),
			Entry("binary with no fields", binary),
			Entry("text with no fields", blank),
			Entry("JSON with fields", setpoint),
			Entry("binary with fields", counts),
			Entry("text with fields", line),
			Entry("binary with only its identifier field", ping),
		)

		It("Should pass the error of a draft to keep and go on past it", func(
			ctx SpecContext,
		) {
			var kept []error
			Expect(resolver.Check(
				ctx,
				db,
				[]write.Write{writeAt(0, given.Key, writeOf(setpoint))},
				map[icd.Key]icd.ICD{given.Key: given},
				nil,
				func(err error) bool {
					kept = append(kept, err)
					return false
				},
			)).To(Succeed())
			Expect(kept).To(HaveExactElements(MatchError(
				`targets.0.message.message: message "Setpoint" has no field on a channel`,
			)))
		})

		It("Should refuse a write with no bindings of a message that the ICD lacks",
			func(ctx SpecContext) {
				Expect(check(ctx, writeAt(0, given.Key, icd.WriteMessage{
					Message: uuid.New(),
				}))).To(MatchError(
					"targets.0.message.message: the ICD Plant does not have the message",
				))
			},
		)

		It("Should refuse a write that binds a field of a message with no fields", func(
			ctx SpecContext,
		) {
			key := temp.Base().Key.String()
			Expect(check(ctx, writeAt(0, given.Key, writeOf(empty, bind(temp))))).
				To(MatchError("targets.0.message.bindings.0: message Empty: field " + key +
					" does not exist: validation error"))
		})

		It("Should refuse a fixed value that no word of its field has", func(
			ctx SpecContext,
		) {
			pos := worded(createValve(ctx).Key)
			m := jsonMessage("Valve", temp, pos)
			valves := icd.ICD{
				Key: uuid.New(), Name: "Valves", Messages: []icd.Message{m},
			}
			checkFixed := func(v payload.Integer) error {
				wm := writeOf(
					m,
					bind(temp),
					fixed(pos, icd.IntegerWriteValue{Value: v}),
				)
				return resolver.Check(
					ctx,
					db,
					[]write.Write{writeAt(0, valves.Key, wm)},
					map[icd.Key]icd.ICD{valves.Key: valves},
					nil,
					nil,
				)
			}
			Expect(checkFixed(1)).To(Succeed())
			Expect(checkFixed(5)).To(MatchError(
				"targets.0.message.bindings.1.value: field pos: no word has the value " +
					"5: validation error",
			))
		})

		It("Should take the enumerations that a write has yet to create", func(
			ctx SpecContext,
		) {
			pending := enumeration.Enumeration{
				Key:  uuid.New(),
				Name: "Valve",
				Entries: []enumeration.Entry{
					{Key: "closed", Value: 0, Name: "Closed"},
					{Key: "open", Value: 1, Name: "Open"},
				},
			}
			pos := worded(pending.Key)
			m := jsonMessage("Valve", pos)
			valves := icd.ICD{
				Key:      uuid.New(),
				Name:     "Valves",
				Messages: []icd.Message{m},
			}
			checkWith := func(enumerations []enumeration.Enumeration) error {
				return resolver.Check(
					ctx,
					db,
					[]write.Write{writeAt(0, valves.Key, writeOf(m, bind(pos)))},
					map[icd.Key]icd.ICD{valves.Key: valves},
					enumerations,
					nil,
				)
			}
			Expect(checkWith([]enumeration.Enumeration{pending})).To(Succeed())
			Expect(checkWith(nil)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("targets.0.message.bindings.0: message Valve: field pos: "+
					"states: "+
					"enumeration "+pending.Key.String()+" does not exist: "+
					"validation error"),
			))
		})

		It("Should look up each channel that a binding names once", func(
			ctx SpecContext,
		) {
			Expect(check(
				ctx,
				writeAt(0, given.Key, writeOf(setpoint, bind(temp))),
				writeAt(1, given.Key, writeOf(
					setpoint,
					bind(temp),
					channelOf(mode.Base().Key, modeKey, nil),
					fixed(limit, icd.FloatWriteValue{Value: 2}),
				)),
				writeAt(2, uuid.New(), writeOf(setpoint, bind(temp))),
			)).To(Succeed())
			Expect(asked).To(HaveExactElements(ConsistOf(valueKey, modeKey)))
		})

		It("Should not look up channels when no binding names one", func(
			ctx SpecContext,
		) {
			Expect(check(ctx, writeAt(0, uuid.New(), writeOf(tagged)))).To(Succeed())
			Expect(asked).To(BeEmpty())
		})

		It("Should return the error of the channel lookup", func(ctx SpecContext) {
			resolver = write.NewResolver(icdSvc, func(
				context.Context,
				gorp.Snapshot,
				[]channel.Key,
			) (map[channel.Key]icdv0.Channel, error) {
				return nil, errors.New("no channels")
			})
			Expect(check(ctx, writeAt(0, given.Key, writeOf(setpoint, bind(temp))))).
				To(MatchError("no channels"))
		})
	})

	Describe("CheckBound", func() {
		var stored icd.ICD
		BeforeEach(func(ctx SpecContext) {
			stored = icd.ICD{
				Name:     "Stored",
				Messages: []icd.Message{setpoint, tagged, empty, binary, blank, ping},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &stored)
			})).To(Succeed())
		})

		DescribeTable("Should return an error at the path of the first write with no "+
			"bindings",
			func(ctx SpecContext, m icd.Message, expected string) {
				Expect(resolver.CheckBound(ctx, db, []write.Write{
					writeAt(0, stored.Key, writeOf(setpoint, bind(temp))),
					writeAt(1, stored.Key, writeOf(m)),
					writeAt(2, stored.Key, writeOf(empty)),
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(`targets.1.message: message "`+m.Name+`" `+expected),
				))
			},
			Entry("JSON with no fields", empty, "has no fields"),
			Entry("binary with no fields", binary, "has no fields"),
			Entry("text with no fields", blank, "has no fields"),
			Entry("a message with fields", tagged, "has no field on a channel"),
			Entry(
				"a message with only its identifier field",
				ping,
				"has only its identifier field",
			),
		)

		DescribeTable(
			"Should pass writes that a task can start with",
			func(ctx SpecContext, w func() write.Write) {
				Expect(resolver.CheckBound(ctx, db, []write.Write{w()})).To(Succeed())
			},
			Entry("a write that binds a channel", func() write.Write {
				return writeAt(0, stored.Key, writeOf(setpoint, bind(temp)))
			}),
			Entry("a write of an ICD that does not exist", func() write.Write {
				return writeAt(0, uuid.New(), writeOf(empty))
			}),
			Entry("a write of a message that does not exist", func() write.Write {
				return writeAt(0, stored.Key, writeOf(jsonMessage("Gone")))
			}),
			Entry("a request with no bindings", func() write.Write {
				return requestOf(stored.Key, writeOf(tagged))
			}),
		)
	})

	Describe("NewChecker", func() {
		It("Should hold the stored ICDs and the channels of the bindings and the tags",
			func(ctx SpecContext) {
				stored := icd.ICD{Name: "Plant", Messages: []icd.Message{setpoint}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdSvc.NewWriter(tx).Create(ctx, &stored)
				})).To(Succeed())
				held[modeKey] = icdv0.Channel{Name: "mode", DataType: telem.Uint8T}
				c := MustSucceed(resolver.NewChecker(
					ctx,
					db,
					[]write.Write{
						writeAt(0, stored.Key, writeOf(setpoint, bind(temp))),
					},
					[]channel.Key{modeKey},
					nil,
					nil,
				))
				payloads := MustSucceed(
					c.Payloads(writeOf(setpoint, bind(temp)), stored.Key, "target"),
				)
				Expect(payloads.Channels()).To(Equal(channel.Keys{valueKey}))
				Expect(c.Channels()).To(Equal(held))
				Expect(asked).To(HaveExactElements(ConsistOf(valueKey, modeKey)))
			},
		)

		It("Should hold a given ICD without retrieving it", func(ctx SpecContext) {
			given := icd.ICD{
				Key:      uuid.New(),
				Name:     "Given",
				Messages: []icd.Message{setpoint},
			}
			wm := writeOf(setpoint, bind(temp))
			c := MustSucceed(resolver.NewChecker(
				ctx,
				db,
				[]write.Write{writeAt(0, given.Key, wm)},
				nil,
				map[icd.Key]icd.ICD{given.Key: given},
				nil,
			))
			payloads := MustSucceed(c.Payloads(wm, given.Key, "target"))
			Expect(payloads.Channels()).To(Equal(channel.Keys{valueKey}))
		})

		It("Should return a validation error for an ICD that does not exist", func(
			ctx SpecContext,
		) {
			missing := uuid.New()
			c := MustSucceed(resolver.NewChecker(
				ctx,
				db,
				[]write.Write{writeAt(0, missing, writeOf(tagged))},
				nil,
				nil,
				nil,
			))
			Expect(
				c.Payloads(writeOf(tagged), missing, "target"),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("icd: ICD %s does not exist", missing)),
				))
		})
	})

	Describe("Hash", func() {
		var stored icd.ICD
		BeforeEach(func(ctx SpecContext) {
			stored = icd.ICD{Name: "Plant", Messages: []icd.Message{setpoint, tagged}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &stored)
			})).To(Succeed())
		})
		sum := func(ctx context.Context, writes ...write.Write) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(resolver.Hash(ctx, db, &h, writes)).To(Succeed())
			return h.Sum()
		}
		// setPointer sets the pointer of f, a field of m, to pointer.
		setPointer := func(
			ctx context.Context,
			m icd.Message,
			f icd.JSONField,
			pointer string,
		) {
			GinkgoHelper()
			path := []string{
				"messages", m.Key.String(),
				"payload", "fields", f.Base().Key.String(),
				"pointer",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, stored.Key, icd.NewSetAction(
					icd.SetPayload{Path: path, Value: pointer},
				))
			})).To(Succeed())
		}

		// reframed creates a copy of stored, under a new key, that frames with framing.
		reframed := func(ctx context.Context, framing icd.Framing) icd.Key {
			GinkgoHelper()
			other := stored
			other.Key, other.Handle, other.Name = uuid.New(), "", "Framed plant"
			other.Framing = &framing
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			return other.Key
		}

		It("Should cover the framing of the ICD of a framed write", func(
			ctx SpecContext,
		) {
			wm := writeOf(setpoint, bind(temp))
			slip := reframed(ctx, icd.Framing{Variant: icd.SlipFraming{}})
			Expect(sum(ctx, framed(writeAt(0, slip, wm)))).
				ToNot(Equal(sum(ctx, framed(writeAt(0, stored.Key, wm)))))
		})

		It("Should not cover the framing of the ICD of a write", func(
			ctx SpecContext,
		) {
			wm := writeOf(setpoint, bind(temp))
			slip := reframed(ctx, icd.Framing{Variant: icd.SlipFraming{}})
			Expect(sum(ctx, writeAt(0, slip, wm))).
				To(Equal(sum(ctx, writeAt(0, stored.Key, wm))))
		})

		It("Should give the same sum for the same writes", func(ctx SpecContext) {
			w := writeAt(0, stored.Key, writeOf(setpoint, bind(temp)))
			Expect(sum(ctx, w)).To(Equal(sum(ctx, w)))
		})

		It("Should change when the payload of a message that a write sends changes",
			func(ctx SpecContext) {
				w := writeAt(0, stored.Key, writeOf(setpoint, bind(temp)))
				before := sum(ctx, w)
				setPointer(ctx, setpoint, temp, "/temperature")
				Expect(sum(ctx, w)).ToNot(Equal(before))
			},
		)

		It("Should not change when a message that no write sends changes", func(
			ctx SpecContext,
		) {
			w := writeAt(0, stored.Key, writeOf(setpoint, bind(temp)))
			before := sum(ctx, w)
			setPointer(ctx, tagged, id, "/uuid")
			Expect(sum(ctx, w)).To(Equal(before))
		})

		It("Should mark a write of a message that the ICD lacks", func(
			ctx SpecContext,
		) {
			lacked := writeAt(0, stored.Key, writeOf(binary))
			Expect(sum(ctx, lacked)).ToNot(Equal(sum(ctx)))
		})

		It("Should change when the value of an entry that a field names changes, "+
			"and not when its name changes", func(ctx SpecContext) {
			valve := createValve(ctx)
			pos := worded(valve.Key)
			m := jsonMessage("Valve", pos)
			valves := icd.ICD{Name: "Valves", Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &valves)
			})).To(Succeed())
			setOpen := func(value float64, name string) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return enums.NewWriter(tx).Apply(
						ctx,
						valve.Key,
						enumeration.NewSetAction(enumeration.SetPayload{
							Path: []string{"entries"},
							Value: []enumeration.Entry{
								{Key: "closed", Value: 0, Name: "Closed"},
								{Key: "open", Value: value, Name: name},
							},
						}),
					)
				})).To(Succeed())
			}
			w := writeAt(0, valves.Key, writeOf(m, bind(pos)))
			before := sum(ctx, w)
			setOpen(1, "Opened")
			Expect(sum(ctx, w)).To(Equal(before))
			setOpen(2, "Opened")
			Expect(sum(ctx, w)).ToNot(Equal(before))
		})

		Describe("A request", func() {
			// setReply sets the value at segments of the message m of stored.
			setReply := func(
				ctx context.Context,
				m icd.Message,
				value any,
				segments ...string,
			) {
				GinkgoHelper()
				path := append([]string{"messages", m.Key.String()}, segments...)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdSvc.NewWriter(tx).Apply(ctx, stored.Key, icd.NewSetAction(
						icd.SetPayload{Path: path, Value: value},
					))
				})).To(Succeed())
			}

			It("Should change when the replies of the request message change", func(
				ctx SpecContext,
			) {
				w := requestOf(stored.Key, writeOf(setpoint))
				before := sum(ctx, w)
				setReply(ctx, setpoint, []string{tagged.Key.String()}, "replies")
				Expect(sum(ctx, w)).ToNot(Equal(before))
			})

			It("Should change when the reply time of the request message changes",
				func(ctx SpecContext) {
					w := requestOf(stored.Key, writeOf(setpoint))
					before := sum(ctx, w)
					setReply(ctx, setpoint, int64(50*telem.Millisecond), "reply_time")
					Expect(sum(ctx, w)).ToNot(Equal(before))
				},
			)

			DescribeTable("Should change when the HTTP request of the message of an "+
				"HTTP write changes, and only then",
				func(ctx SpecContext, http bool) {
					w := writeAt(0, stored.Key, writeOf(setpoint, bind(temp)))
					w.HTTP = http
					before := sum(ctx, w)
					setReply(ctx, setpoint, icd.HTTPRequest{
						Method: xhttp.MethodPut,
						Path:   "/setpoint",
					}, "http")
					if http {
						Expect(sum(ctx, w)).ToNot(Equal(before))
					} else {
						Expect(sum(ctx, w)).To(Equal(before))
					}
				},
				Entry("an HTTP write", true),
				Entry("a write that is not HTTP", false),
			)

			It("Should not change when the reply time of a message that a write "+
				"sends changes", func(ctx SpecContext) {
				w := writeAt(0, stored.Key, writeOf(setpoint, bind(temp)))
				before := sum(ctx, w)
				setReply(ctx, setpoint, int64(50*telem.Millisecond), "reply_time")
				Expect(sum(ctx, w)).To(Equal(before))
			})
		})

		It("Should fail for an ICD that does not exist", func(ctx SpecContext) {
			h := content.NewHash()
			missing := writeAt(0, uuid.New(), writeOf(setpoint, bind(temp)))
			Expect(resolver.Hash(ctx, db, &h, []write.Write{missing})).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("HashChannels", func() {
		sum := func(ctx context.Context, writes ...write.Write) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(resolver.HashChannels(ctx, db, &h, writes)).To(Succeed())
			return h.Sum()
		}

		It("Should change when the data type of a command channel changes", func(
			ctx SpecContext,
		) {
			w := writeAt(0, plant.Key, writeOf(setpoint, bind(temp)))
			before := sum(ctx, w)
			Expect(asked).To(Equal([][]channel.Key{{valueKey}}))
			held[valueKey] = icdv0.Channel{Name: "value", DataType: telem.Float32T}
			Expect(sum(ctx, w)).ToNot(Equal(before))
		})

		It("Should skip a fixed value and a channel that a client has yet to create",
			func(ctx SpecContext) {
				w := writeAt(0, plant.Key, writeOf(
					setpoint,
					fixed(temp, icd.FloatWriteValue{Value: 5}),
					channelOf(temp.Base().Key, 0, nil),
				))
				Expect(sum(ctx, w)).To(Equal(sum(ctx)))
				Expect(asked).To(BeEmpty())
			},
		)
	})
})
