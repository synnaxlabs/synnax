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
	"context"
	"fmt"
	"math"
	"math/big"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/compiler"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// integerRange returns the smallest and the largest value of an integer type.
func integerRange(bits uint, signed bool) (least, most *big.Int) {
	one := big.NewInt(1)
	if signed {
		half := new(big.Int).Lsh(one, bits-1)
		return new(big.Int).Neg(half), new(big.Int).Sub(half, one)
	}
	return new(big.Int), new(big.Int).Sub(new(big.Int).Lsh(one, bits), one)
}

// convert returns v by factor. A factor that is not whole multiplies in f64.
func convert(v *big.Int, factor float64) *big.Int {
	if factor == math.Trunc(factor) {
		whole, _ := big.NewFloat(factor).Int(nil)
		return whole.Mul(whole, v)
	}
	f, _ := new(big.Float).SetInt(v).Float64()
	truncated, _ := big.NewFloat(f * factor).Int(nil)
	return truncated
}

var _ = Describe("Calculations with two units", func() {
	var (
		overflows int
		r         wazero.Runtime
	)
	BeforeEach(func(ctx SpecContext) {
		overflows = 0
		r = wazero.NewRuntime(ctx)
		DeferCleanup(func(ctx SpecContext) error { return r.Close(ctx) })
		MustSucceed(r.NewHostModuleBuilder("series").
			NewFunctionBuilder().
			WithFunc(func(context.Context) { overflows++ }).
			Export("unit_overflow").
			Instantiate(ctx))
	})

	instantiate := func(ctx SpecContext, source string) api.Module {
		GinkgoHelper()
		prog := MustSucceed(text.Parse(text.Text{Raw: source}))
		inter, diag := text.Analyze(ctx, prog, NewRoot(nil))
		// A factor that is not whole gives a warning.
		Expect(diag.Ok()).To(BeTrue(), diag.String())
		return MustSucceed(r.Instantiate(
			ctx, MustSucceed(compiler.Compile(ctx, inter)).WASM,
		))
	}

	operators := []struct {
		text, name string
		apply      func(z, x, y *big.Int) *big.Int
	}{
		{"+", "add", (*big.Int).Add},
		{"-", "sub", (*big.Int).Sub},
		{"*", "mul", (*big.Int).Mul},
	}

	DescribeTable("Should give the exact result, or the bound that it is past",
		func(ctx SpecContext, bits uint, signed bool) {
			kind := fmt.Sprintf("u%d", bits)
			if signed {
				kind = fmt.Sprintf("i%d", bits)
			}
			least, most := integerRange(bits, signed)
			var values []*big.Int
			for _, base := range []*big.Int{
				least, most, new(big.Int),
				new(big.Int).Quo(most, big.NewInt(60)),
				new(big.Int).Quo(most, big.NewInt(1000)),
				new(big.Int).Quo(least, big.NewInt(1000)),
				new(big.Int).Sqrt(most),
			} {
				for offset := int64(-2); offset <= 2; offset++ {
					v := new(big.Int).Add(base, big.NewInt(offset))
					if v.Cmp(least) >= 0 && v.Cmp(most) <= 0 {
						values = append(values, v)
					}
				}
			}
			pairs := [][2]string{
				{"min", "s"},
				{"s", "min"},
				{"ms", "s"},
				{"d", "ns"},
				{"GPa", "pPa"},
				{"pPa", "GPa"},
				{"psi", "Pa"},
				{"Pa", "psi"},
			}
			var source strings.Builder
			for _, op := range operators {
				for i, pair := range pairs {
					fmt.Fprintf(
						&source,
						"func %[1]s%[2]d() {a %[3]s %[4]s, b %[3]s %[5]s} %[3]s {\n"+
							"return %[3]s(a %[6]s b)\n}\n",
						op.name, i, kind, pair[0], pair[1], op.text,
					)
				}
			}
			mod := instantiate(ctx, source.String())
			// encode returns v as a WASM value, which has 32 bits for a narrow type.
			encode := func(v *big.Int) uint64 {
				low := new(big.Int).SetUint64(math.MaxUint32)
				if bits == 64 {
					low.SetUint64(math.MaxUint64)
				}
				return low.And(low, v).Uint64()
			}
			for _, op := range operators {
				for i, pair := range pairs {
					fn := mod.ExportedFunction(fmt.Sprintf("%s%d", op.name, i))
					left := units.In(types.I64(), pair[0]).Unit
					right := units.In(types.I64(), pair[1]).Unit
					common := types.CommonUnit(left, right)
					for _, a := range values {
						for _, b := range values {
							expected := op.apply(
								new(big.Int),
								convert(a, types.UnitFactor(left, common)),
								convert(b, types.UnitFactor(right, common)),
							)
							fits := true
							if expected.Cmp(least) < 0 {
								expected, fits = least, false
							} else if expected.Cmp(most) > 0 {
								expected, fits = most, false
							}
							overflows = 0
							result := MustSucceed(fn.Call(ctx, encode(a), encode(b)))
							if result[0] != encode(expected) ||
								(overflows == 0) != fits {
								Fail(fmt.Sprintf(
									"%s %s %s %s %s: got %d with %d overflows, not %s",
									a, pair[0], op.text, b, pair[1],
									result[0], overflows, expected,
								))
							}
						}
					}
				}
			}
		},
		Entry("i8", uint(8), true),
		Entry("i16", uint(16), true),
		Entry("i32", uint(32), true),
		Entry("i64", uint(64), true),
		Entry("u8", uint(8), false),
		Entry("u16", uint(16), false),
		Entry("u32", uint(32), false),
		Entry("u64", uint(64), false),
	)
})
