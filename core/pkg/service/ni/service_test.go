// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni_test

import (
	"context"
	"encoding/json/v2"
	"maps"
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat   *status.Service
		scales *scale.Service
		svc    *ni.Service
		tasks  *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		MustOpen(
			group.OpenService(
				ctx,
				group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
			),
		)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		svc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     db,
			Status: stat,
			Scale:  scales,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: stat,
			Stores: svc.Stores(),
		}))
	})

	Describe("OpenService", func() {
		DescribeTable(
			"Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*ni.ServiceConfig)) {
				cfg := ni.ServiceConfig{DB: db, Status: stat, Scale: scales}
				unset(&cfg)
				Expect(ni.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *ni.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *ni.ServiceConfig) { c.Status = nil }),
			Entry("scale", "scale", func(c *ni.ServiceConfig) { c.Scale = nil }),
		)

		It("Should open the chassis and device services", func() {
			Expect(svc.Chassis).ToNot(BeNil())
			Expect(svc.Devices).ToNot(BeNil())
		})
	})

	Describe("Stores", func() {
		It("Should expose one store per NI task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				"ni_analog_read",
				"ni_analog_write",
				"ni_counter_read",
				"ni_digital_read",
				"ni_digital_write",
				"ni_scanner",
			))
		})
	})

	channel := func(data msgpack.EncodedJSON) map[string]any {
		GinkgoHelper()
		channels, ok := data["channels"].([]any)
		Expect(ok).To(BeTrue())
		Expect(channels).To(HaveLen(1))
		ch, ok := channels[0].(map[string]any)
		Expect(ok).To(BeTrue())
		return ch
	}

	Describe("Write", func() {
		It("Should store a decoded analog read config under the given key", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{
				"sample_rate": 25,
				"stream_rate": 5,
				"channels":    []any{},
			}))
			data := MustSucceed(svc.AnalogRead.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["sample_rate"]).To(BeNumerically("==", 25))
			Expect(data["stream_rate"]).To(BeNumerically("==", 5))
		})

		It("Should apply analog read schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.AnalogRead.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
			Expect(data["stream_rate"]).To(BeNumerically("==", 5))
		})

		It("Should apply analog write schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(
				tasks.Create(ctx, svc.AnalogWrite, msgpack.EncodedJSON{}),
			)
			data := MustSucceed(svc.AnalogWrite.Read(ctx, db, key))
			Expect(data["state_rate"]).To(BeNumerically("==", 10))
		})

		It("Should apply counter read schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(
				tasks.Create(ctx, svc.CounterRead, msgpack.EncodedJSON{}),
			)
			data := MustSucceed(svc.CounterRead.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
		})

		It("Should apply digital read schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(
				tasks.Create(ctx, svc.DigitalRead, msgpack.EncodedJSON{}),
			)
			data := MustSucceed(svc.DigitalRead.Read(ctx, db, key))
			Expect(data["sample_rate"]).To(BeNumerically("==", 10))
		})

		It("Should apply digital write schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(
				tasks.Create(ctx, svc.DigitalWrite, msgpack.EncodedJSON{}),
			)
			data := MustSucceed(svc.DigitalWrite.Read(ctx, db, key))
			Expect(data["state_rate"]).To(BeNumerically("==", 10))
		})

		It("Should apply scanner schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scanner, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scanner.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})

		It("Should keep a deliberate zero on a grouped default", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogWrite, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":  "ao_voltage",
					"range": map[string]any{"lower": -10, "upper": 0},
					"custom_scale": map[string]any{
						"type":       "map",
						"scaled_min": -5,
						"scaled_max": 0,
					},
				}},
			}))
			data := MustSucceed(svc.AnalogWrite.Read(ctx, db, key))
			ch := channel(data)
			Expect(ch["range"]).To(SatisfyAll(
				HaveKeyWithValue("lower", BeNumerically("==", -10)),
				HaveKeyWithValue("upper", BeNumerically("==", 0)),
			))
			scale, ok := ch["custom_scale"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(scale["scaled_min"]).To(BeNumerically("==", -5))
			Expect(scale["scaled_max"]).To(BeNumerically("==", 0))
			// The untouched pre-scaled pair is all zero, so its group still fills.
			Expect(scale["pre_scaled_max"]).To(BeNumerically("==", 1))
		})

		It("Should fill a grouped default when every member is zero", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{
				"channels": []any{map[string]any{"type": "ai_voltage"}},
			}))
			data := MustSucceed(svc.AnalogRead.Read(ctx, db, key))
			ch := channel(data)
			Expect(ch["range"]).To(SatisfyAll(
				HaveKeyWithValue("lower", BeNumerically("==", 0)),
				HaveKeyWithValue("upper", BeNumerically("==", 1)),
			))
		})

		It("Should keep a deliberate zero on a counter channel range", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.CounterRead, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":  "ci_velocity_linear",
					"range": map[string]any{"lower": -10, "upper": 0},
				}},
			}))
			data := MustSucceed(svc.CounterRead.Read(ctx, db, key))
			ch := channel(data)
			Expect(ch["range"]).To(SatisfyAll(
				HaveKeyWithValue("lower", BeNumerically("==", -10)),
				HaveKeyWithValue("upper", BeNumerically("==", 0)),
			))
		})

		It("Should fill a counter channel range when both bounds are zero", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.CounterRead, msgpack.EncodedJSON{
				"channels": []any{map[string]any{"type": "ci_frequency"}},
			}))
			data := MustSucceed(svc.CounterRead.Read(ctx, db, key))
			ch := channel(data)
			Expect(ch["range"]).To(SatisfyAll(
				HaveKeyWithValue("lower", BeNumerically("==", 2)),
				HaveKeyWithValue("upper", BeNumerically("==", 100)),
			))
		})

		It(
			"Should return the analog read validation error for an invalid channel",
			func(
				ctx SpecContext,
			) {
				Expect(
					svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
						"channels": []any{map[string]any{
							"type":            "ai_voltage",
							"terminal_config": "BOGUS",
						}},
					}),
				).Error().
					To(MatchError(ContainSubstring("invalid terminal_config: BOGUS")))
			},
		)

		It(
			"Should return the analog write validation error for an invalid channel",
			func(
				ctx SpecContext,
			) {
				Expect(
					svc.AnalogWrite.Prepare(
						ctx,
						db,
						uuid.New(),
						"",
						msgpack.EncodedJSON{
							"channels": []any{map[string]any{
								"type": "ao_voltage",
								"custom_scale": map[string]any{
									"type":             "linear",
									"pre_scaled_units": "BOGUS",
								},
							}},
						},
					),
				).Error().
					To(MatchError(ContainSubstring("invalid pre_scaled_units: BOGUS")))
			},
		)

		It(
			"Should reject a voltage-mode sensitivity unit on a charge accelerometer",
			func(ctx SpecContext) {
				Expect(
					svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
						"channels": []any{map[string]any{
							"type":              "ai_accel_charge",
							"sensitivity_units": "mVoltsPerG",
						}},
					}),
				).Error().
					To(MatchError(
						ContainSubstring("invalid sensitivity_units: mVoltsPerG"),
					))
			},
		)

		It(
			"Should return the counter read validation error for an invalid channel",
			func(
				ctx SpecContext,
			) {
				Expect(
					svc.CounterRead.Prepare(
						ctx,
						db,
						uuid.New(),
						"",
						msgpack.EncodedJSON{
							"channels": []any{map[string]any{
								"type":  "ci_frequency",
								"units": "BOGUS",
							}},
						},
					),
				).Error().
					To(MatchError(ContainSubstring("invalid units: BOGUS")))
			},
		)

		It("Should reject a digital read line above 31", func(ctx SpecContext) {
			Expect(
				svc.DigitalRead.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{map[string]any{"port": 0, "line": 32}},
				}),
			).Error().
				To(MatchError(ContainSubstring("must be less than or equal to 31")))
		})

		DescribeTable("Should reject a frequency that is not positive",
			func(ctx SpecContext, frequency float64, reason string) {
				Expect(
					svc.AnalogWrite.Prepare(
						ctx,
						db,
						uuid.New(),
						"",
						msgpack.EncodedJSON{
							"channels": []any{map[string]any{
								"type":      "ao_func_gen",
								"frequency": frequency,
							}},
						},
					),
				).Error().To(MatchError(ContainSubstring(reason)))
			},
			Entry("zero", 0.0, "must be greater than 0"),
			Entry("negative", -5.0, "must be greater than 0"),
			Entry("NaN", math.NaN(), "unsupported value: NaN"),
		)

		It("Should reject an edit that sets a stored frequency to 0", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogWrite, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":      "ao_func_gen",
					"key":       "gen",
					"frequency": 2.5,
				}},
			}))
			c := MustSucceed(patch.Begin(patch.Set{
				Path:  []string{"config", "channels", "gen", "frequency"},
				Value: 0.0,
			})).Next()
			Expect(svc.AnalogWrite.Edit(ctx, db, key, "", []patch.Cursor{c})).
				Error().To(MatchError(ContainSubstring("must be greater than 0")))
		})

		It("Should accept a positive function generator frequency", func(
			ctx SpecContext,
		) {
			Expect(
				svc.AnalogWrite.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{map[string]any{
						"type":      "ao_func_gen",
						"frequency": 2.5,
					}},
				}),
			).Error().ToNot(HaveOccurred())
		})

		DescribeTable("Should reject a channel whose minimum is not below its maximum",
			func(ctx SpecContext, store func() config.Store, ch map[string]any) {
				Expect(store().Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{ch},
				})).Error().To(MatchError(ContainSubstring(
					"must be less than upper",
				)))
			},
			Entry("an analog input", func() config.Store { return svc.AnalogRead },
				map[string]any{
					"type":  "ai_voltage",
					"range": map[string]any{"lower": 5, "upper": -5},
				}),
			Entry("an analog output", func() config.Store { return svc.AnalogWrite },
				map[string]any{
					"type":  "ao_voltage",
					"range": map[string]any{"lower": 1, "upper": 1},
				}),
			Entry("a counter input", func() config.Store { return svc.CounterRead },
				map[string]any{
					"type":  "ci_frequency",
					"range": map[string]any{"lower": 100, "upper": 2},
				}),
		)

		DescribeTable("Should order the range of an older config before checking it",
			func(
				ctx SpecContext,
				store func() config.Store,
				version imex.Version,
				ch map[string]any,
				wantMin, wantMax float64,
			) {
				out := MustSucceed(
					MustSucceed(store().Decode(ctx, version, msgpack.EncodedJSON{
						"channels": []any{ch},
					})).Normalize(ctx, db),
				)
				MustSucceed(store().Prepare(ctx, db, uuid.New(), "", out))
				Expect(channel(out)).To(HaveKeyWithValue("range", SatisfyAll(
					HaveKeyWithValue("lower", BeNumerically("==", wantMin)),
					HaveKeyWithValue("upper", BeNumerically("==", wantMax)),
				)))
			},
			Entry("swapping a reversed legacy analog input",
				func() config.Store { return svc.AnalogRead }, imex.Version(0),
				map[string]any{"type": "ai_voltage", "minVal": 5, "maxVal": -5},
				-5.0, 5.0),
			Entry("giving an equal legacy analog output the default of its type",
				func() config.Store { return svc.AnalogWrite }, imex.Version(0),
				map[string]any{"type": "ao_voltage", "minVal": 1, "maxVal": 1},
				0.0, 1.0),
			Entry("giving an equal legacy counter input the default of its type",
				func() config.Store { return svc.CounterRead }, imex.Version(0),
				map[string]any{"type": "ci_frequency", "minVal": 50, "maxVal": 50},
				2.0, 100.0),
			Entry("swapping a reversed v3 analog input",
				func() config.Store { return svc.AnalogRead }, v3.Version,
				map[string]any{"type": "ai_voltage", "min_val": 5, "max_val": -5},
				-5.0, 5.0),
			Entry("giving an equal v3 analog output the default of its type",
				func() config.Store { return svc.AnalogWrite }, v3.Version,
				map[string]any{"type": "ao_voltage", "min_val": 3, "max_val": 3},
				0.0, 1.0),
			Entry("swapping a reversed v3 counter input",
				func() config.Store { return svc.CounterRead }, v3.Version,
				map[string]any{"type": "ci_frequency", "min_val": 100, "max_val": 2},
				2.0, 100.0),
			Entry("keeping a zero upper of a v3 analog input",
				func() config.Store { return svc.AnalogRead }, v3.Version,
				map[string]any{"type": "ai_voltage", "min_val": -10, "max_val": 0},
				-10.0, 0.0),
			Entry("keeping a zero lower of a v3 counter input",
				func() config.Store { return svc.CounterRead }, v3.Version,
				map[string]any{"type": "ci_frequency", "min_val": 0, "max_val": 50},
				0.0, 50.0),
		)

		It("Should reject a digital write line above 31", func(ctx SpecContext) {
			Expect(
				svc.DigitalWrite.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"channels": []any{map[string]any{"port": 0, "line": 32}},
				}),
			).Error().
				To(MatchError(ContainSubstring("must be less than or equal to 31")))
		})
	})

	Describe("Scales", func() {
		var key scale.Key
		BeforeEach(func(ctx SpecContext) {
			key = MustSucceed(scaletestutil.Create(ctx, db, scales, "V"))
		})
		set := func(ctx context.Context, value any, path ...string) {
			GinkgoHelper()
			Expect(scaletestutil.Set(ctx, db, scales, key, value, path...)).
				To(Succeed())
		}
		create := func(
			ctx context.Context, store config.Store, chs ...any,
		) task.Key {
			GinkgoHelper()
			return MustSucceed(
				tasks.Create(ctx, store, msgpack.EncodedJSON{"channels": chs}),
			)
		}
		input := func(typ string, disabled bool) map[string]any {
			return map[string]any{
				"key": "in", "type": typ, "port": 3,
				"scale": key, "disabled": disabled,
			}
		}

		DescribeTable("Should change the config hash with the curve that an enabled "+
			"channel uses",
			func(ctx SpecContext, store func() config.Store, typ string) {
				used := create(ctx, store(), input(typ, false))
				unused := create(ctx, store(), input(typ, true))
				before := MustSucceed(store().Hash(ctx, db, used))
				beforeUnused := MustSucceed(store().Hash(ctx, db, unused))
				set(ctx, "Renamed "+uuid.New().String(), "name")
				Expect(store().Hash(ctx, db, used)).To(Equal(before))
				set(ctx, 250, "curve", "slope")
				Expect(store().Hash(ctx, db, used)).ToNot(Equal(before))
				Expect(store().Hash(ctx, db, unused)).To(Equal(beforeUnused))
			},
			Entry(
				"analog", func() config.Store { return svc.AnalogRead }, "ai_voltage",
			),
			Entry(
				"counter",
				func() config.Store { return svc.CounterRead },
				"ci_frequency",
			),
		)

		DescribeTable("Should refuse the start of a task that reads in another unit",
			func(
				ctx SpecContext,
				store func() config.Store,
				typ, unit, message string,
			) {
				set(ctx, unit, "input_unit")
				key := create(ctx, store(), input(typ, false))
				Expect(store().Check(ctx, db, key)).To(Succeed())
				set(ctx, "psi", "input_unit")
				Expect(store().Check(ctx, db, key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("a voltage",
				func() config.Store { return svc.AnalogRead },
				"ai_voltage", "V", "ai3 reads in V, but its scale",
			),
			Entry("a current",
				func() config.Store { return svc.AnalogRead },
				"ai_current", "A", "ai3 reads in A, but its scale",
			),
			Entry("a sound pressure",
				func() config.Store { return svc.AnalogRead },
				"ai_microphone", "Pa", "ai3 reads in Pa, but its scale",
			),
			Entry("the frequency of a voltage",
				func() config.Store { return svc.AnalogRead },
				"ai_freq_voltage", "Hz", "ai3 reads in Hz, but its scale",
			),
			Entry("a frequency",
				func() config.Store { return svc.CounterRead },
				"ci_frequency", "Hz", "ctr3 reads in Hz, but its scale",
			),
		)
	})

	Describe("Explicit zeros", func() {
		It("Should keep a linear custom scale slope of 0", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogWrite, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type": "ao_voltage",
					"key":  "ao",
					"custom_scale": map[string]any{
						"type":        "linear",
						"slope":       0,
						"y_intercept": 5,
					},
				}},
			}))
			data := MustSucceed(svc.AnalogWrite.Read(ctx, db, key))
			Expect(channel(data)["custom_scale"]).
				To(HaveKeyWithValue("slope", BeNumerically("==", 0)))
		})

		It("Should bound the samples that one read holds", func(ctx SpecContext) {
			in := msgpack.EncodedJSON{
				"sample_rate": 1e9,
				"stream_rate": 1,
				"channels": []any{
					map[string]any{"type": "ai_voltage", "key": "a"},
					map[string]any{
						"type":     "ai_temp_builtin",
						"key":      "b",
						"disabled": true,
					},
				},
			}
			By("Refusing the config in the generated validation")
			var parsed ni.AnalogReadConfig
			Expect(json.Unmarshal(MustSucceed(json.Marshal(in)), &parsed)).To(Succeed())
			Expect(parsed.Validate()).To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
			parsed.StreamRate = 10
			if err := parsed.Validate(); err != nil {
				Expect(err.Error()).ToNot(ContainSubstring("sample_rate"))
			}
			By("Refusing an import at the current version as a save refuses it")
			_, saveErr := svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", in)
			Expect(saveErr).To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
			current := MustSucceed(
				MustSucceed(svc.AnalogRead.Decode(ctx, svc.AnalogRead.Version(), in)).
					Normalize(ctx, db),
			)
			Expect(current["stream_rate"]).To(BeNumerically("==", 1))
			Expect(svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", current)).
				Error().To(MatchError(saveErr.Error()))
			By("Raising the stream rate of an older import, counting enabled channels")
			older := MustSucceed(
				MustSucceed(svc.AnalogRead.Decode(ctx, svc.AnalogRead.Version()-1, in)).
					Normalize(ctx, db),
			)
			Expect(older["stream_rate"]).To(BeNumerically("~", 10, 1e-9))
		})

		It("Should give a v2 divisor of 0 the default on import", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.CounterRead.Decode(ctx, v2.Version,
				msgpack.EncodedJSON{"channels": []any{map[string]any{
					"type":    "ci_frequency",
					"key":     "ci",
					"divisor": 0,
				}}},
			)).Normalize(ctx, db))
			Expect(channel(out)).To(HaveKeyWithValue("divisor", BeNumerically("==", 4)))
		})

		It("Should clear a device the Core does not hold on import", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.DigitalWrite.Decode(ctx, v3.Version,
				msgpack.EncodedJSON{"device": "01BB4F2A", "channels": []any{}},
			)).Normalize(ctx, db))
			Expect(out["device"]).To(BeNil())
			read := MustSucceed(MustSucceed(svc.AnalogRead.Decode(ctx, v3.Version,
				msgpack.EncodedJSON{"channels": []any{map[string]any{
					"type":   "ai_voltage",
					"key":    "ai",
					"device": "01BB4F2A",
				}}},
			)).Normalize(ctx, db))
			Expect(channel(read)["device"]).To(BeNil())
		})

		Describe("An edit to one end of a channel's range", func() {
			var key task.Key
			BeforeEach(func(ctx SpecContext) {
				key = MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{
					"channels": []any{map[string]any{
						"type":  "ai_voltage",
						"key":   "ai",
						"range": map[string]any{"lower": -1, "upper": 0},
					}},
				}))
			})

			setEnd := func(end string, value float64) patch.Cursor {
				GinkgoHelper()
				return MustSucceed(patch.Begin(patch.Set{
					Path:  []string{"config", "channels", "ai", "range", end},
					Value: value,
				})).Next()
			}

			DescribeTable("Should store the edit",
				func(ctx SpecContext, ends []string, lower, upper float64) {
					values := map[string]float64{"lower": lower, "upper": upper}
					edits := lo.Map(ends, func(end string, _ int) patch.Cursor {
						return setEnd(end, values[end])
					})
					rec, changed := MustSucceed2(
						svc.AnalogRead.Edit(ctx, db, key, "", edits),
					)
					Expect(changed).To(BeFalse())
					Expect(rec.Write(ctx, db)).To(Succeed())
					data := MustSucceed(svc.AnalogRead.Read(ctx, db, key))
					Expect(channel(data)["range"]).To(SatisfyAll(
						HaveKeyWithValue("lower", BeNumerically("==", lower)),
						HaveKeyWithValue("upper", BeNumerically("==", upper)),
					))
				},
				Entry("one end, and keep the other", []string{"upper"}, -1.0, 5.0),
				Entry(
					"both ends, in an order that passes through an empty range",
					[]string{"lower", "upper"}, 2.0, 5.0,
				),
			)

			It("Should refuse an end that leaves the range empty", func(
				ctx SpecContext,
			) {
				Expect(svc.AnalogRead.Edit(ctx, db, key, "", []patch.Cursor{
					setEnd("lower", 2),
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("must be less than upper")),
				))
			})
		})

		It("Should fill the default range when an edit removes it", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"type":  "ai_voltage",
					"key":   "ai",
					"range": map[string]any{"lower": 0, "upper": 5},
				}},
			}))
			c := MustSucceed(patch.Begin(patch.Remove{
				Path: []string{"config", "channels", "ai"},
				Key:  "range",
			})).Next()
			rec, changed := MustSucceed2(svc.AnalogRead.Edit(
				ctx, db, key, "", []patch.Cursor{c},
			))
			Expect(changed).To(BeTrue())
			Expect(rec.Write(ctx, db)).To(Succeed())
			data := MustSucceed(svc.AnalogRead.Read(ctx, db, key))
			Expect(channel(data)).To(HaveKeyWithValue("range", HaveKeyWithValue(
				"upper", BeNumerically("==", 1),
			)))
		})
	})

	DescribeTable("Should reject a scan config with an invalid rate",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Scanner.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "rate: must be greater than 0"),
		Entry("negative", -1.0, "rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "rate: must be less than or equal to 1e+09"),
	)

	DescribeTable(
		"Should reject a read config with an invalid rate",
		func(ctx SpecContext, sampleRate, streamRate float64, msg string) {
			for _, store := range []config.Store{
				svc.AnalogRead,
				svc.CounterRead,
				svc.DigitalRead,
			} {
				Expect(store.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"sample_rate": sampleRate,
					"stream_rate": streamRate,
				})).Error().To(MatchError(ContainSubstring(msg)), store.Type())
			}
		},
		Entry("zero sample rate", 0.0, 0.0, "sample_rate: must be greater than 0"),
		Entry(
			"negative sample rate",
			-1.0,
			-2.0,
			"sample_rate: must be greater than 0",
		),
		Entry("zero stream rate", 10.0, 0.0, "stream_rate: must be greater than 0"),
		Entry(
			"negative stream rate",
			10.0,
			-1.0,
			"stream_rate: must be greater than or equal to 0",
		),
		Entry(
			"stream rate above 1 GHz",
			10.0,
			2e9,
			"stream_rate: must be less than or equal to 1e+09",
		),
	)

	It("Should bound the samples in one read across the channels", func(
		ctx SpecContext,
	) {
		cfg := func(n int) msgpack.EncodedJSON {
			channels := make([]any, n)
			for i := range channels {
				channels[i] = map[string]any{"type": "ai_voltage", "port": i}
			}
			return msgpack.EncodedJSON{
				"sample_rate": 6e7,
				"stream_rate": 1.0,
				"channels":    channels,
			}
		}
		Expect(svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", cfg(1))).
			Error().ToNot(HaveOccurred())
		Expect(svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", cfg(2))).
			Error().To(MatchError(ContainSubstring(
			"sample_rate: must be at most 100,000,000 times the stream rate, " +
				"divided by the number of channels that are not disabled, or by 1 " +
				"when there are none",
		)))
	})

	DescribeTable("Should leave disabled channels out of the read-size bound",
		func(ctx SpecContext, disabledType string) {
			cfg := msgpack.EncodedJSON{
				"sample_rate": 6e7,
				"stream_rate": 1.0,
				"channels": []any{
					map[string]any{"type": "ai_voltage", "port": 0},
					map[string]any{"type": disabledType, "port": 1, "disabled": true},
				},
			}
			Expect(svc.AnalogRead.Prepare(ctx, db, uuid.New(), "", cfg)).
				Error().ToNot(HaveOccurred())
		},
		Entry("a variant with a base", "ai_voltage"),
		Entry("the built-in temperature variant", "ai_temp_builtin"),
	)

	DescribeTable("Should leave disabled counter and digital channels out of the "+
		"read-size bound",
		func(ctx SpecContext, store func() config.Store, ch map[string]any) {
			cfg := func(disabled bool) msgpack.EncodedJSON {
				second := maps.Clone(ch)
				second["port"], second["disabled"] = 1, disabled
				return msgpack.EncodedJSON{
					"sample_rate": 6e7,
					"stream_rate": 1.0,
					"channels":    []any{ch, second},
				}
			}
			Expect(store().Prepare(ctx, db, uuid.New(), "", cfg(false))).
				Error().To(MatchError(ContainSubstring(
				"sample_rate: must be at most 100,000,000 times the stream rate",
			)))
			MustSucceed(store().Prepare(ctx, db, uuid.New(), "", cfg(true)))
		},
		Entry("counter read",
			func() config.Store { return svc.CounterRead },
			map[string]any{"type": "ci_frequency", "port": 0},
		),
		Entry("digital read",
			func() config.Store { return svc.DigitalRead },
			map[string]any{"port": 0, "line": 0},
		),
	)

	DescribeTable("Should reject a write config with an invalid state rate",
		func(ctx SpecContext, rate float64, msg string) {
			for _, store := range []config.Store{svc.AnalogWrite, svc.DigitalWrite} {
				Expect(store.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"state_rate": rate,
				})).Error().To(
					MatchError(ContainSubstring(msg)),
					store.Type(),
				)
			}
		},
		Entry("zero", 0.0, "state_rate: must be greater than 0"),
		Entry("negative", -1.0, "state_rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "state_rate: must be less than or equal to 1e+09"),
	)

	DescribeTable("Should reject a write config with an invalid execution rate",
		func(ctx SpecContext, rate float64, msg string) {
			for _, store := range []config.Store{svc.AnalogWrite, svc.DigitalWrite} {
				Expect(store.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
					"execution_rate": rate,
				})).Error().To(
					MatchError(ContainSubstring(msg)),
					store.Type(),
				)
			}
		},
		Entry("negative", -1.0, "execution_rate: must be greater than or equal to 0"),
		Entry(
			"above 1 GHz",
			2e9,
			"execution_rate: must be less than or equal to 1e+09",
		),
	)

	DescribeTable("Should bound an imported rate above 1 GHz by its version",
		func(
			ctx SpecContext,
			store func() config.Store,
			field string,
			inOlder bool,
		) {
			s := store()
			in := msgpack.EncodedJSON{field: 1e10}
			By("Refusing an import at the current version as a save refuses it")
			_, saveErr := s.Prepare(ctx, db, uuid.New(), "", in)
			Expect(saveErr).To(MatchError(ContainSubstring(
				field + ": must be less than or equal to 1e+09",
			)))
			current := MustSucceed(MustSucceed(s.Decode(ctx, s.Version(), in)).
				Normalize(ctx, db))
			Expect(s.Prepare(ctx, db, uuid.New(), "", current)).
				Error().To(MatchError(saveErr.Error()))
			if !inOlder {
				return
			}
			By("Lowering the rate of an older import to 1 GHz")
			older := MustSucceed(MustSucceed(s.Decode(ctx, s.Version()-1, in)).
				Normalize(ctx, db))
			Expect(older[field]).To(BeNumerically("==", 1e9))
		},
		Entry(
			"scan rate",
			func() config.Store { return svc.Scanner },
			"rate",
			true,
		),
		Entry(
			"digital write state rate",
			func() config.Store { return svc.DigitalWrite },
			"state_rate",
			true,
		),
		Entry(
			"digital write execution rate, which no older version has",
			func() config.Store { return svc.DigitalWrite },
			"execution_rate",
			false,
		),
	)
})
