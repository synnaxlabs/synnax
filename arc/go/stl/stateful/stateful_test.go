// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stateful_test

import (
	stdstrings "strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Vars", func() {
	var (
		rt      *testutil.Runtime
		seriesS *series.ProgramState
		strS    *strings.ProgramState
		mod     *stateful.Host
	)

	call := func(ctx SpecContext, fn string, args ...uint64) []uint64 {
		return rt.Call(ctx, "stateful", fn, args...)
	}
	callU32 := func(ctx SpecContext, fn string, args ...uint64) uint32 {
		return testutil.AsU32(call(ctx, fn, args...)[0])
	}
	callU64 := func(ctx SpecContext, fn string, args ...uint64) uint64 {
		return call(ctx, fn, args...)[0]
	}
	loadF32 := func(ctx SpecContext, args ...uint64) float32 {
		return testutil.AsF32(call(ctx, "load_f32", args...)[0])
	}
	loadF64 := func(ctx SpecContext, args ...uint64) float64 {
		return testutil.AsF64(call(ctx, "load_f64", args...)[0])
	}

	BeforeEach(func(ctx SpecContext) {
		rt = testutil.NewRuntime(ctx)
		seriesS = series.NewProgramState()
		strS = strings.NewProgramState()
		mod = MustSucceed(stateful.NewHost(ctx, rt.Underlying(), seriesS, strS))
		rt.Passthrough(ctx, "stateful")
	})

	AfterEach(func(ctx SpecContext) {
		Expect(rt.Close(ctx)).To(Succeed())
	})

	Describe("i32 scalar types", func() {
		It("Should load initial value and persist stores", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(42)),
			).To(Equal(uint32(42)))
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(99)),
			).To(Equal(uint32(42)))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_i32",
				testutil.U32(0),
				testutil.U32(100),
			)
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(99)),
			).To(Equal(uint32(100)))
		})

		It("Should keep different varIDs independent", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(ctx, "stateful", "store_u8", testutil.U32(0), testutil.U32(10))
			rt.CallVoid(ctx, "stateful", "store_u8", testutil.U32(1), testutil.U32(20))
			Expect(
				callU32(ctx, "load_u8", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(10)))
			Expect(
				callU32(ctx, "load_u8", testutil.U32(1), testutil.U32(0)),
			).To(Equal(uint32(20)))
		})

		It("Should return latest value after overwrite", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(0), testutil.U32(10))
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(0), testutil.U32(20))
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(0), testutil.U32(30))
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(30)))
		})

		It(
			"Should use stored value instead of init on subsequent loads",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(42)),
				).To(Equal(uint32(42)))
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(100),
				)
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(99)),
				).To(Equal(uint32(100)))
			},
		)
	})

	Describe("i64 scalar types", func() {
		It("Should load initial value and persist stores", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			Expect(
				callU64(ctx, "load_u64", testutil.U32(0), testutil.U64(1000)),
			).To(Equal(uint64(1000)))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_u64",
				testutil.U32(0),
				testutil.U64(2000),
			)
			Expect(
				callU64(ctx, "load_u64", testutil.U32(0), testutil.U64(0)),
			).To(Equal(uint64(2000)))
		})

		It(
			"Should create inner map on store to a fresh node key",
			func(ctx SpecContext) {
				mod.SetNodeKey("fresh")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i64",
					testutil.U32(0),
					testutil.I64(999),
				)
				Expect(
					callU64(ctx, "load_i64", testutil.U32(0), testutil.I64(0)),
				).To(Equal(uint64(999)))
			},
		)
	})

	Describe("float types", func() {
		It("Should load and store f32", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			Expect(
				loadF32(ctx, testutil.U32(0), testutil.F32(3.14)),
			).To(Equal(float32(3.14)))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_f32",
				testutil.U32(0),
				testutil.F32(2.718),
			)
			Expect(
				loadF32(ctx, testutil.U32(0), testutil.F32(0)),
			).To(Equal(float32(2.718)))
		})

		It(
			"Should create inner map on f32 store to a fresh node key",
			func(ctx SpecContext) {
				mod.SetNodeKey("fresh")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_f32",
					testutil.U32(0),
					testutil.F32(1.5),
				)
				Expect(
					loadF32(ctx, testutil.U32(0), testutil.F32(0)),
				).To(Equal(float32(1.5)))
			},
		)

		It("Should load and store f64", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			Expect(
				loadF64(ctx, testutil.U32(0), testutil.F64(3.14159)),
			).To(Equal(3.14159))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_f64",
				testutil.U32(0),
				testutil.F64(2.71828),
			)
			Expect(
				loadF64(ctx, testutil.U32(0), testutil.F64(0)),
			).To(Equal(2.71828))
		})

		It(
			"Should create inner map on f64 store to a fresh node key",
			func(ctx SpecContext) {
				mod.SetNodeKey("fresh")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_f64",
					testutil.U32(0),
					testutil.F64(9.99),
				)
				Expect(
					loadF64(ctx, testutil.U32(0), testutil.F64(0)),
				).To(Equal(9.99))
			},
		)
	})

	Describe("bool scalar type", func() {
		It("Should load initial value and persist stores", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			Expect(
				callU32(ctx, "load_bool", testutil.U32(0), testutil.U32(1)),
			).To(Equal(uint32(1)))
			Expect(
				callU32(ctx, "load_bool", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(1)))
			rt.CallVoid(ctx, "stateful", "store_bool", testutil.U32(0), testutil.U32(0))
			Expect(
				callU32(ctx, "load_bool", testutil.U32(0), testutil.U32(1)),
			).To(Equal(uint32(0)))
		})
	})

	Describe("node key isolation", func() {
		It("Should isolate state between different node keys", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_i32",
				testutil.U32(0),
				testutil.U32(100),
			)
			mod.SetNodeKey("node2")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_i32",
				testutil.U32(0),
				testutil.U32(200),
			)
			mod.SetNodeKey("node1")
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(100)))
			mod.SetNodeKey("node2")
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(200)))
		})
	})

	Describe("string state", func() {
		It("Should load and store strings via handles", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			initH := strS.Create("initial")
			rh := callU32(ctx, "load_str", testutil.U32(0), testutil.U32(initH))
			Expect(rh).To(Equal(initH))
			Expect(MustBeOK(strS.Get(rh))).To(Equal("initial"))
			newH := strS.Create("updated")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_str",
				testutil.U32(0),
				testutil.U32(newH),
			)
			rh2 := callU32(ctx, "load_str", testutil.U32(0), testutil.U32(0))
			Expect(MustBeOK(strS.Get(rh2))).To(Equal("updated"))
		})

		It("Should load a stored string for each of 100,000 samples", func(
			ctx SpecContext,
		) {
			mod.SetNodeKey("node1")
			h := strS.Create(stdstrings.Repeat("a", 1<<20))
			rt.CallVoid(ctx, "stateful", "store_str", testutil.U32(0), testutil.U32(h))
			for range 100_000 {
				callU32(ctx, "load_str", testutil.U32(0), testutil.U32(0))
			}
		})

		It(
			"Should create a new handle on reload with stored value",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				h := strS.Create("persisted")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_str",
					testutil.U32(0),
					testutil.U32(h),
				)
				rh := callU32(ctx, "load_str", testutil.U32(0), testutil.U32(0))
				Expect(MustBeOK(strS.Get(rh))).To(Equal("persisted"))
			},
		)

		It("Should silently ignore store with invalid handle", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_str",
				testutil.U32(0),
				testutil.U32(9999),
			)
			fallbackH := strS.Create("fallback")
			Expect(
				MustBeOK(
					strS.Get(
						callU32(
							ctx,
							"load_str",
							testutil.U32(0),
							testutil.U32(fallbackH),
						),
					),
				),
			).To(Equal("fallback"))
		})
	})

	Describe("NewSymbols", func() {
		It("Should declare every series host func", func() {
			mod := stateful.NewSymbols()[0]
			names := make([]string, 0, len(mod.Children()))
			for _, child := range mod.Children() {
				names = append(names, child.Name)
			}
			Expect(names).To(ContainElements(
				"load_series",
				"store_series",
				"set_series_element",
			))
		})
	})

	Describe("series state", func() {
		It("Should load a large stored series for each of 100,000 samples", func(
			ctx SpecContext,
		) {
			mod.SetNodeKey("node1")
			h := seriesS.Store(telem.MakeSeries(telem.Float64T, 1<<17))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_series_f64",
				testutil.U32(0),
				testutil.U32(h),
			)
			for range 100_000 {
				callU32(ctx, "load_series_f64", testutil.U32(0), testutil.U32(0))
			}
		})

		It("Should load and store series via handles", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			initH := seriesS.Store(telem.NewSeriesV(1.0, 2.0, 3.0))
			rh := callU32(ctx, "load_series_f64", testutil.U32(0), testutil.U32(initH))
			Expect(rh).To(Equal(initH))
			Expect(MustBeOK(seriesS.Get(rh)).Len()).To(Equal(int64(3)))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_series_f64",
				testutil.U32(0),
				testutil.U32(seriesS.Store(telem.NewSeriesV(10.0, 20.0))),
			)
			ser2 := MustBeOK(
				seriesS.Get(
					callU32(ctx, "load_series_f64", testutil.U32(0), testutil.U32(0)),
				),
			)
			Expect(ser2.Len()).To(Equal(int64(2)))
			Expect(ser2.ValueAt[float64](0)).To(Equal(10.0))
		})

		It("Should load and store bool series via handles", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			initH := seriesS.Store(telem.NewSeriesV(true, false, true))
			rh := callU32(ctx, "load_series_bool", testutil.U32(0), testutil.U32(initH))
			Expect(rh).To(Equal(initH))
			Expect(MustBeOK(seriesS.Get(rh)).Len()).To(Equal(int64(3)))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_series_bool",
				testutil.U32(0),
				testutil.U32(seriesS.Store(telem.NewSeriesV(false, true))),
			)
			ser2 := MustBeOK(
				seriesS.Get(
					callU32(ctx, "load_series_bool", testutil.U32(0), testutil.U32(0)),
				),
			)
			Expect(ser2.Len()).To(Equal(int64(2)))
			Expect(ser2.ValueAt[bool](0)).To(BeFalse())
		})

		It(
			"Should set an element of the handle and of the state",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				initH := seriesS.Store(telem.NewSeriesV[int64](1, 2, 3))
				callU32(ctx, "load_series_i64", testutil.U32(0), testutil.U32(initH))
				Expect(callU32(
					ctx,
					"set_series_element_i64",
					testutil.U32(0),
					testutil.U32(initH),
					testutil.I32(-1),
					testutil.I64(7),
				)).To(Equal(initH))
				Expect(
					MustBeOK(seriesS.Get(initH)).ValueAt[int64](2),
				).To(Equal(int64(7)))
				stored := MustBeOK(seriesS.Get(
					callU32(ctx, "load_series_i64", testutil.U32(0), testutil.U32(0)),
				))
				Expect(stored.ValueAt[int64](2)).To(Equal(int64(7)))
				Expect(stored.ValueAt[int64](0)).To(Equal(int64(1)))
			},
		)

		It("Should set an element of a bool series", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			initH := seriesS.Store(telem.NewSeriesV(false, false))
			callU32(ctx, "load_series_bool", testutil.U32(0), testutil.U32(initH))
			callU32(
				ctx,
				"set_series_element_bool",
				testutil.U32(0),
				testutil.U32(initH),
				testutil.I32(0),
				testutil.U32(42),
			)
			stored := MustBeOK(seriesS.Get(
				callU32(ctx, "load_series_bool", testutil.U32(0), testutil.U32(0)),
			))
			Expect(stored.ValueAt[bool](0)).To(BeTrue())
			Expect(stored.ValueAt[bool](1)).To(BeFalse())
		})

		It("Should set an element of a str series", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			set := func(handle uint32, index int32, value uint32) {
				GinkgoHelper()
				Expect(callU32(
					ctx,
					"set_series_element_str",
					testutil.U32(0),
					testutil.U32(handle),
					testutil.I32(index),
					testutil.U32(value),
				)).To(Equal(handle))
			}
			load := func(init uint32) uint32 {
				return callU32(
					ctx, "load_series_str", testutil.U32(0), testutil.U32(init),
				)
			}
			read := func(handle uint32) []string {
				GinkgoHelper()
				return MustBeOK(seriesS.Get(handle)).Unmarshal[string]()
			}
			initH := seriesS.Store(telem.NewSeriesV("a", "b"))
			load(initH)
			set(initH, -1, strS.Create("long"))
			Expect(read(initH)).To(Equal([]string{"a", "long"}))

			By("Writing through a view of the state")
			view := load(0)
			set(view, 0, 0)
			Expect(read(view)).To(Equal([]string{"", "long"}))
			Expect(read(load(0))).To(Equal([]string{"", "long"}))

			By("Ignoring an unknown string")
			set(view, 0, 9999)
			Expect(read(load(0))).To(Equal([]string{"", "long"}))
		})

		It("Should panic on an element outside the series", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			initH := seriesS.Store(telem.NewSeriesV[float64](1, 2))
			callU32(ctx, "load_series_f64", testutil.U32(0), testutil.U32(initH))
			Expect(func() {
				call(
					ctx,
					"set_series_element_f64",
					testutil.U32(0),
					testutil.U32(initH),
					testutil.I32(2),
					testutil.F64(1),
				)
			}).To(PanicWith(ContainSubstring(
				"index 2 out of bounds for series of size 2",
			)))
		})

		It(
			"Should deep copy on initial load so mutations don't corrupt state",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				initSer := telem.NewSeriesV[int32](1, 2, 3)
				initH := seriesS.Store(initSer)
				callU32(ctx, "load_series_i32", testutil.U32(0), testutil.U32(initH))
				initSer.Data[0] = 0xFF
				stored := MustBeOK(
					seriesS.Get(
						callU32(
							ctx,
							"load_series_i32",
							testutil.U32(0),
							testutil.U32(0),
						),
					),
				)
				Expect(stored.ValueAt[int32](0)).To(Equal(int32(1)))
			},
		)

		It(
			"Should deep copy on store so mutations don't corrupt state",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				ser := telem.NewSeriesV[int32](10, 20, 30)
				rt.CallVoid(
					ctx,
					"stateful",
					"store_series_i32",
					testutil.U32(0),
					testutil.U32(seriesS.Store(ser)),
				)
				ser.Data[0] = 0xFF
				stored := MustBeOK(
					seriesS.Get(
						callU32(
							ctx,
							"load_series_i32",
							testutil.U32(0),
							testutil.U32(0),
						),
					),
				)
				Expect(stored.ValueAt[int32](0)).To(Equal(int32(10)))
			},
		)

		It(
			"Should isolate series state between different node keys",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_series_f64",
					testutil.U32(0),
					testutil.U32(seriesS.Store(telem.NewSeriesV(1.0, 2.0))),
				)
				mod.SetNodeKey("node2")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_series_f64",
					testutil.U32(0),
					testutil.U32(seriesS.Store(telem.NewSeriesV(100.0, 200.0, 300.0))),
				)
				mod.SetNodeKey("node1")
				Expect(
					MustBeOK(
						seriesS.Get(
							callU32(
								ctx,
								"load_series_f64",
								testutil.U32(0),
								testutil.U32(0),
							),
						),
					).Len(),
				).To(Equal(int64(2)))
				mod.SetNodeKey("node2")
				Expect(
					MustBeOK(
						seriesS.Get(
							callU32(
								ctx,
								"load_series_f64",
								testutil.U32(0),
								testutil.U32(0),
							),
						),
					).Len(),
				).To(Equal(int64(3)))
			},
		)
	})

	Describe("ClearNode", func() {
		It(
			"Should re-initialize a scalar variable on the next load",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(100),
				)
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(7)),
				).To(Equal(uint32(100)))
				mod.ClearNode("node1")
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(7)),
				).To(Equal(uint32(7)))
			},
		)

		It("Should clear every scalar type held for the node", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(ctx, "stateful", "store_u8", testutil.U32(0), testutil.U32(1))
			rt.CallVoid(ctx, "stateful", "store_u16", testutil.U32(0), testutil.U32(2))
			rt.CallVoid(ctx, "stateful", "store_u32", testutil.U32(0), testutil.U32(3))
			rt.CallVoid(ctx, "stateful", "store_u64", testutil.U32(0), testutil.U64(4))
			rt.CallVoid(ctx, "stateful", "store_i8", testutil.U32(0), testutil.U32(5))
			rt.CallVoid(ctx, "stateful", "store_i16", testutil.U32(0), testutil.U32(6))
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(0), testutil.U32(7))
			rt.CallVoid(ctx, "stateful", "store_i64", testutil.U32(0), testutil.I64(8))
			rt.CallVoid(
				ctx,
				"stateful",
				"store_f32",
				testutil.U32(0),
				testutil.F32(9.5),
			)
			rt.CallVoid(
				ctx,
				"stateful",
				"store_f64",
				testutil.U32(0),
				testutil.F64(10.5),
			)
			rt.CallVoid(ctx, "stateful", "store_bool", testutil.U32(0), testutil.U32(1))

			mod.ClearNode("node1")

			Expect(
				callU32(ctx, "load_u8", testutil.U32(0), testutil.U32(200)),
			).To(Equal(uint32(200)))
			Expect(
				callU32(ctx, "load_u16", testutil.U32(0), testutil.U32(201)),
			).To(Equal(uint32(201)))
			Expect(
				callU32(ctx, "load_u32", testutil.U32(0), testutil.U32(202)),
			).To(Equal(uint32(202)))
			Expect(
				callU64(ctx, "load_u64", testutil.U32(0), testutil.U64(203)),
			).To(Equal(uint64(203)))
			Expect(
				callU32(ctx, "load_i8", testutil.U32(0), testutil.U32(100)),
			).To(Equal(uint32(100)))
			Expect(
				callU32(ctx, "load_i16", testutil.U32(0), testutil.U32(205)),
			).To(Equal(uint32(205)))
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(206)),
			).To(Equal(uint32(206)))
			Expect(
				callU64(ctx, "load_i64", testutil.U32(0), testutil.I64(207)),
			).To(Equal(uint64(207)))
			Expect(
				loadF32(ctx, testutil.U32(0), testutil.F32(20.5)),
			).To(Equal(float32(20.5)))
			Expect(
				loadF64(ctx, testutil.U32(0), testutil.F64(21.5)),
			).To(Equal(21.5))
			Expect(
				callU32(ctx, "load_bool", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(0)))
		})

		It("Should clear every varID held for the node", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(0), testutil.U32(10))
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(1), testutil.U32(20))
			rt.CallVoid(ctx, "stateful", "store_i32", testutil.U32(2), testutil.U32(30))
			mod.ClearNode("node1")
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
			).To(Equal(uint32(0)))
			Expect(
				callU32(ctx, "load_i32", testutil.U32(1), testutil.U32(0)),
			).To(Equal(uint32(0)))
			Expect(
				callU32(ctx, "load_i32", testutil.U32(2), testutil.U32(0)),
			).To(Equal(uint32(0)))
		})

		It(
			"Should leave state held for other node keys untouched",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(100),
				)
				mod.SetNodeKey("node2")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(200),
				)

				mod.ClearNode("node1")

				mod.SetNodeKey("node1")
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
				).To(Equal(uint32(0)))
				mod.SetNodeKey("node2")
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
				).To(Equal(uint32(200)))
			},
		)

		It("Should clear string state", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_str",
				testutil.U32(0),
				testutil.U32(strS.Create("persisted")),
			)
			Expect(
				MustBeOK(
					strS.Get(
						callU32(
							ctx,
							"load_str",
							testutil.U32(0),
							testutil.U32(strS.Create("fresh")),
						),
					),
				),
			).To(Equal("persisted"))
			mod.ClearNode("node1")
			Expect(
				MustBeOK(
					strS.Get(
						callU32(
							ctx,
							"load_str",
							testutil.U32(0),
							testutil.U32(strS.Create("fresh")),
						),
					),
				),
			).To(Equal("fresh"))
		})

		It("Should clear series state", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_series_f64",
				testutil.U32(0),
				testutil.U32(seriesS.Store(telem.NewSeriesV(1.0, 2.0, 3.0))),
			)
			Expect(
				MustBeOK(
					seriesS.Get(
						callU32(
							ctx,
							"load_series_f64",
							testutil.U32(0),
							testutil.U32(0),
						),
					),
				).Len(),
			).To(Equal(int64(3)))
			mod.ClearNode("node1")
			initH := seriesS.Store(telem.NewSeriesV(9.0))
			Expect(
				callU32(ctx, "load_series_f64", testutil.U32(0), testutil.U32(initH)),
			).To(Equal(initH))
		})

		It(
			"Should allow state to be re-established after a clear",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(100),
				)
				mod.ClearNode("node1")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(300),
				)
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
				).To(Equal(uint32(300)))
			},
		)

		It("Should be idempotent", func(ctx SpecContext) {
			mod.SetNodeKey("node1")
			rt.CallVoid(
				ctx,
				"stateful",
				"store_i32",
				testutil.U32(0),
				testutil.U32(100),
			)
			mod.ClearNode("node1")
			mod.ClearNode("node1")
			Expect(
				callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(42)),
			).To(Equal(uint32(42)))
		})

		It(
			"Should be a no-op for a node key that holds no state",
			func(ctx SpecContext) {
				mod.SetNodeKey("node1")
				rt.CallVoid(
					ctx,
					"stateful",
					"store_i32",
					testutil.U32(0),
					testutil.U32(100),
				)
				mod.ClearNode("never-seen")
				Expect(
					callU32(ctx, "load_i32", testutil.U32(0), testutil.U32(0)),
				).To(Equal(uint32(100)))
			},
		)
	})
})
