// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	compiler "github.com/synnaxlabs/arc/compiler/wasm"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/wasm"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

var _ = Describe("ImportedOnly", func() {
	var (
		rt     wazero.Runtime
		binary = compiler.FunctionType{
			Params:  []compiler.ValueType{compiler.F64, compiler.F64},
			Results: []compiler.ValueType{compiler.F64},
		}
		// guest compiles a module that imports the function name of module, and exports
		// a function "call" that calls it.
		guest = func(ctx context.Context, module, name string) wazero.CompiledModule {
			GinkgoHelper()
			m := compiler.NewModule()
			imported := m.AddImport(module, name, binary)
			w := compiler.NewWriter()
			w.WriteLocalGet(0)
			w.WriteLocalGet(1)
			w.WriteOpcode(compiler.OpCall)
			w.WriteLEB128Unsigned(uint64(imported))
			m.AddExport(
				"call",
				compiler.ExportKindFunc,
				m.AddFunction(m.AddType(binary), nil, w.Bytes()),
			)
			return MustSucceed(rt.CompileModule(ctx, m.Generate()))
		}
		call = func(ctx context.Context, g wazero.CompiledModule) float64 {
			GinkgoHelper()
			mod := MustSucceed(rt.InstantiateModule(ctx, g, wazero.NewModuleConfig()))
			return api.DecodeF64(MustSucceed(mod.ExportedFunction("call").Call(
				ctx,
				api.EncodeF64(2),
				api.EncodeF64(10),
			))[0])
		}
	)
	BeforeEach(func(ctx SpecContext) {
		rt = wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler())
		DeferCleanup(func(ctx SpecContext) error { return rt.Close(ctx) })
	})

	It(
		"Should build only the host functions that the guest imports",
		func(ctx SpecContext) {
			g := guest(ctx, "math", "pow_f64")
			hosts := wasm.ImportedOnly(rt, g)
			MustSucceed(stlmath.NewHost(ctx, hosts))
			MustSucceed(series.NewHost(
				ctx, hosts, series.NewProgramState(), strings.NewProgramState(),
			))
			Expect(rt.Module("math").ExportedFunctionDefinitions()).
				To(And(HaveLen(1), HaveKey("pow_f64")))
			Expect(rt.Module(series.Name).ExportedFunctionDefinitions()).To(BeEmpty())
			Expect(call(ctx, g)).To(Equal(math.Pow(2, 10)))
		},
	)

	It("Should not build a function of the same name in another module",
		func(ctx SpecContext) {
			hosts := wasm.ImportedOnly(rt, guest(ctx, "other", "pow_f64"))
			MustSucceed(stlmath.NewHost(ctx, hosts))
			Expect(rt.Module("math").ExportedFunctionDefinitions()).To(BeEmpty())
		},
	)

	DescribeTable(
		"Should keep each step of a function",
		func(ctx SpecContext, add func(wazero.HostFunctionBuilder) wazero.HostFunctionBuilder) {
			g := guest(ctx, "host", "add")
			f := wasm.ImportedOnly(rt, g).
				NewHostModuleBuilder("host").
				NewFunctionBuilder()
			MustSucceed(add(f).
				WithName("sum").
				WithParameterNames("a", "b").
				WithResultNames("c").
				Export("add").
				Instantiate(ctx))
			def := rt.Module("host").ExportedFunctionDefinitions()["add"]
			Expect(def.Name()).To(Equal("sum"))
			Expect(def.ParamNames()).To(Equal([]string{"a", "b"}))
			Expect(def.ResultNames()).To(Equal([]string{"c"}))
			Expect(call(ctx, g)).To(Equal(12.0))
		},
		Entry(
			"a Go func",
			func(b wazero.HostFunctionBuilder) wazero.HostFunctionBuilder {
				return b.WithFunc(func(_ context.Context, a, b float64) float64 {
					return a + b
				})
			},
		),
		Entry(
			"a GoFunction",
			func(b wazero.HostFunctionBuilder) wazero.HostFunctionBuilder {
				return b.WithGoFunction(
					api.GoFunc(
						func(_ context.Context, stack []uint64) { addStack(stack) },
					),
					[]api.ValueType{api.ValueTypeF64, api.ValueTypeF64},
					[]api.ValueType{api.ValueTypeF64},
				)
			},
		),
		Entry("a GoModuleFunction",
			func(b wazero.HostFunctionBuilder) wazero.HostFunctionBuilder {
				return b.WithGoModuleFunction(
					api.GoModuleFunc(
						func(_ context.Context, _ api.Module, stack []uint64) {
							addStack(stack)
						},
					),
					[]api.ValueType{api.ValueTypeF64, api.ValueTypeF64},
					[]api.ValueType{api.ValueTypeF64},
				)
			},
		),
	)
})

func addStack(stack []uint64) {
	stack[0] = api.EncodeF64(api.DecodeF64(stack[0]) + api.DecodeF64(stack[1]))
}
