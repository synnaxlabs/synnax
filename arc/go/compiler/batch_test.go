// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

var _ = Describe("Batch wrapper", func() {
	var r wazero.Runtime
	BeforeEach(func(ctx SpecContext) {
		r = wazero.NewRuntime(ctx)
		DeferCleanup(func(ctx SpecContext) {
			Expect(r.Close(ctx)).To(Succeed())
		})
	})

	instantiate := func(
		ctx SpecContext,
		source, key string,
	) (api.Module, api.Function) {
		GinkgoHelper()
		output := MustSucceed(compile(ctx, source))
		mod := MustSucceed(r.Instantiate(ctx, output.WASM))
		return mod, mod.ExportedFunction(key + compiler.BatchSuffix)
	}

	It("Should compute a whole series in one call", func(ctx SpecContext) {
		mod, batch := instantiate(ctx, `
		func scale() {x f64, k f64} f64 {
			return x * k
		}
		`, "scale")
		Expect(batch).ToNot(BeNil())
		var (
			mem    = mod.Memory()
			out    = uint32(0x8000)
			xs     = uint32(0x8100)
			k      = uint32(0x8200)
			values = []float64{1, 2, 3, 4}
		)
		for i, v := range values {
			Expect(mem.WriteFloat64Le(xs+uint32(i)*8, v)).To(BeTrue())
		}
		Expect(mem.WriteFloat64Le(k, 2.5)).To(BeTrue())
		// A stride of zero holds k fixed across every sample.
		MustSucceed(batch.Call(ctx, uint64(len(values)), uint64(out),
			uint64(xs), 8, uint64(k), 0))
		for i, v := range values {
			Expect(MustBeOK(mem.ReadFloat64Le(out + uint32(i)*8))).To(Equal(v * 2.5))
		}
	})

	It("Should write nothing when the count is zero", func(ctx SpecContext) {
		mod, batch := instantiate(ctx, `
		func double() {x i64} i64 {
			return x * 2
		}
		`, "double")
		Expect(batch).ToNot(BeNil())
		mem := mod.Memory()
		Expect(mem.WriteUint64Le(0x8000, math.MaxUint64)).To(BeTrue())
		MustSucceed(batch.Call(ctx, 0, 0x8000, 0x8100, 8))
		Expect(MustBeOK(mem.ReadUint64Le(0x8000))).To(Equal(uint64(math.MaxUint64)))
	})

	It("Should truncate narrow samples to their own width", func(ctx SpecContext) {
		mod, batch := instantiate(ctx, `
		func offset() {x u8} u8 {
			return x + 1
		}
		`, "offset")
		Expect(batch).ToNot(BeNil())
		mem := mod.Memory()
		Expect(mem.Write(0x8100, []byte{7, 254, 255})).To(BeTrue())
		MustSucceed(batch.Call(ctx, 3, 0x8000, 0x8100, 1))
		Expect(MustBeOK(mem.Read(0x8000, 3))).To(Equal([]byte{8, 255, 0}))
	})

	It("Should sign-extend narrow signed samples", func(ctx SpecContext) {
		mod, batch := instantiate(ctx, `
		func half() {x i8} i8 {
			return x / 2
		}
		`, "half")
		Expect(batch).ToNot(BeNil())
		mem := mod.Memory()
		Expect(mem.Write(0x8100, []byte{0xFE, 0xFF, 1})).To(BeTrue())
		MustSucceed(batch.Call(ctx, 3, 0x8000, 0x8100, 1))
		Expect(MustBeOK(mem.Read(0x8000, 3))).To(Equal([]byte{0xFF, 0, 0}))
	})

	DescribeTable(
		"Should match a per-sample call for a narrow expression",
		func(ctx SpecContext, source string, sample []byte, arg uint64, expected int64) {
			mod, batch := instantiate(ctx, source, "test")
			Expect(batch).ToNot(BeNil())
			mem := mod.Memory()
			Expect(mem.Write(0x8100, sample)).To(BeTrue())
			MustSucceed(batch.Call(ctx, 1, 0x8000, 0x8100, uint64(len(sample))))
			Expect(int64(MustBeOK(mem.ReadUint64Le(0x8000)))).To(Equal(expected))
			results := MustSucceed(mod.ExportedFunction("test").Call(ctx, arg))
			Expect(int64(results[0])).To(Equal(expected))
		},
		Entry("i8 cast of 200 is negative", `
		func test() {x i32} i64 {
			if i8(x) < 0 {
				return 1
			}
			return 0
		}
		`, []byte{200, 0, 0, 0}, api.EncodeI32(200), int64(1)),
		Entry("i8 cast of 200 is -56", `
		func test() {x i32} i64 {
			return i64(i8(x))
		}
		`, []byte{200, 0, 0, 0}, api.EncodeI32(200), int64(-56)),
		Entry("u8 255 plus 1 divided by 2 is 0", `
		func test() {x u8} i64 {
			return i64((x + 1) / 2)
		}
		`, []byte{0xFF}, api.EncodeI32(255), int64(0)),
		Entry("i8 minimum negated is not positive", `
		func test() {x i8} i64 {
			if -x > 0 {
				return 1
			}
			return 0
		}
		`, []byte{0x80}, api.EncodeI32(-128), int64(0)),
		Entry("i8 minimum negated is -128", `
		func test() {x i8} i64 {
			return i64(-x)
		}
		`, []byte{0x80}, api.EncodeI32(-128), int64(-128)),
		Entry("i8 cast of an i64 511 is -1", `
		func test() {x i64} i64 {
			return i64(i8(x))
		}
		`, []byte{0xFF, 0x01, 0, 0, 0, 0, 0, 0}, api.EncodeI64(511), int64(-1)),
		Entry("i16 cast of 40000 is negative", `
		func test() {x i32} i64 {
			if i16(x) < 0 {
				return 1
			}
			return 0
		}
		`, []byte{0x40, 0x9C, 0, 0}, api.EncodeI32(40000), int64(1)),
		Entry("i16 cast of 40000 is -25536", `
		func test() {x i32} i64 {
			return i64(i16(x))
		}
		`, []byte{0x40, 0x9C, 0, 0}, api.EncodeI32(40000), int64(-25536)),
		Entry("u16 65535 plus 1 divided by 2 is 0", `
		func test() {x u16} i64 {
			return i64((x + 1) / 2)
		}
		`, []byte{0xFF, 0xFF}, api.EncodeI32(65535), int64(0)),
		Entry("i16 minimum negated is not positive", `
		func test() {x i16} i64 {
			if -x > 0 {
				return 1
			}
			return 0
		}
		`, []byte{0x00, 0x80}, api.EncodeI32(-32768), int64(0)),
		Entry("i16 minimum negated is -32768", `
		func test() {x i16} i64 {
			return i64(-x)
		}
		`, []byte{0x00, 0x80}, api.EncodeI32(-32768), int64(-32768)),
		Entry("i16 cast of an i64 131071 is -1", `
		func test() {x i64} i64 {
			return i64(i16(x))
		}
		`, []byte{0xFF, 0xFF, 0x01, 0, 0, 0, 0, 0}, api.EncodeI64(131071), int64(-1)),
	)

	DescribeTable("Should emit no wrapper for a non-vectorizable signature",
		func(ctx SpecContext, source, key string) {
			output := MustSucceed(compile(ctx, source))
			compiled := MustSucceed(r.CompileModule(ctx, output.WASM))
			DeferCleanup(compiled.Close)
			Expect(compiled.ExportedFunctions()).
				ToNot(HaveKey(key + compiler.BatchSuffix))
		},
		Entry("string return", `
		func label() {x i64} str {
			return "hello"
		}
		`, "label"),
		Entry("string parameter", `
		func size() {s str} i64 {
			return 1
		}
		`, "size"),
		Entry("series parameter", `
		func total() {s series i64} i64 {
			return len(s)
		}
		`, "total"),
	)

	It("Should mark a function that reads a chan series to run once", func(
		ctx SpecContext,
	) {
		output := MustSucceed(compileWithHostImports(ctx, `
		func count(from chan series f64) f64 {
			return f64(len(from))
		}
		func add() {x f64} f64 {
			return x + count(sensor)
		}
		func double() {x f64} f64 {
			return x * 2.0
		}
		`, []symbol.Symbol{{
			Name: "sensor",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   1,
		}}))
		compiled := MustSucceed(r.CompileModule(ctx, output.WASM))
		DeferCleanup(compiled.Close)
		Expect(compiled.ExportedFunctions()).To(And(
			HaveKey("double"+compiler.BatchSuffix),
			Not(HaveKey("double"+compiler.OnceSuffix)),
			Not(HaveKey("add"+compiler.BatchSuffix)),
			HaveKey("add"+compiler.OnceSuffix),
			HaveKey("count"+compiler.OnceSuffix),
		))
	})
})
