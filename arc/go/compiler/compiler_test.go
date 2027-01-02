// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	stltime "github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// compile compiles source and expects its analysis to raise one diagnostic of each of
// warnings and no other.
func compile(
	ctx context.Context,
	source string,
	warnings ...diagnostics.Kind,
) (compiler.Output, error) {
	GinkgoHelper()
	prog := MustSucceed(text.Parse(text.Text{Raw: source}))
	inter, diag := text.Analyze(ctx, prog, NewRoot(nil))
	if len(warnings) == 0 {
		Expect(diag).To(HaveNoDiagnostics())
	} else {
		matchers := make([]any, len(warnings))
		for i, w := range warnings {
			matchers[i] = HaveField("Code", w.Code)
		}
		Expect(*diag).To(ConsistOf(matchers...))
	}
	return compiler.Compile(ctx, inter)
}

func compileWithHostImports(
	ctx context.Context,
	source string,
	resolver []symbol.Symbol,
) (compiler.Output, error) {
	GinkgoHelper()
	prog := MustSucceed(text.Parse(text.Text{Raw: source}))
	inter, diag := text.Analyze(ctx, prog, NewRoot(nil, resolver...))
	Expect(diag).To(HaveNoDiagnostics())
	return compiler.Compile(ctx, inter)
}

func inferReturnType(expected any) string {
	switch expected.(type) {
	case float64:
		return "f64"
	case float32:
		return "f32"
	case int64:
		return "i64"
	case int32:
		return "i32"
	case int16:
		return "i16"
	case int8:
		return "i8"
	case uint64:
		return "u64"
	case uint32:
		return "u32"
	case uint16:
		return "u16"
	case uint8:
		return "u8"
	case bool:
		return "bool"
	default:
		return "i64"
	}
}

func assertResult(result uint64, expected any) {
	GinkgoHelper()
	switch v := expected.(type) {
	case float64:
		Expect(math.Float64frombits(result)).To(Equal(v))
	case float32:
		Expect(math.Float32frombits(uint32(result))).To(Equal(v))
	case int64:
		Expect(int64(result)).To(Equal(v))
	case int32:
		Expect(int32(result)).To(Equal(v))
	case int16:
		Expect(int16(result)).To(Equal(v))
	case int8:
		Expect(int8(result)).To(Equal(v))
	case uint64:
		Expect(result).To(Equal(v))
	case uint32:
		Expect(uint32(result)).To(Equal(v))
	case uint16:
		Expect(uint16(result)).To(Equal(v))
	case uint8:
		Expect(uint8(result)).To(Equal(v))
	case bool:
		if v {
			Expect(result).ToNot(BeZero())
		} else {
			Expect(result).To(BeZero())
		}
	}
}

// cycleNow is the stamp bound to the time host, standing in for the one a runtime
// loop pushes before each cycle. Guest calls to now() return it.
const cycleNow = 1750 * telem.SecondTS

// bindDefaultModules binds all default STL modules to the given wazero.Runtime.
// Returns the string module, string state, and channel state for post-instantiation
// setup.
func bindDefaultModules(
	ctx context.Context,
	r wazero.Runtime,
) (*stlstrings.Host, *stlstrings.ProgramState, *stlchannels.ProgramState) {
	GinkgoHelper()
	stringsState := stlstrings.NewProgramState()
	seriesState := series.NewProgramState()
	channelState := stlchannels.NewProgramState(nil, nil)
	MustSucceed(stateful.NewHost(ctx, r, seriesState, stringsState))
	MustSucceed(series.NewHost(ctx, r, seriesState, stringsState))
	stringsMod := MustSucceed(stlstrings.NewHost(ctx, r, stringsState, nil))
	MustSucceed(stlmath.NewHost(ctx, r))
	MustSucceed(stlerrors.NewHost(ctx, r, nil))
	MustSucceed(stltime.NewHost(
		ctx,
		r,
		stringsState,
		channelState,
		discardReport,
	)).SetNow(cycleNow)
	MustSucceed(stlchannels.NewHost(ctx, r, channelState, stringsState))
	return stringsMod, stringsState, channelState
}

// bindMockChannelModule registers mock channel host functions under the
// "channels" WASM module for test use.
func bindMockChannelModule(
	ctx context.Context,
	r wazero.Runtime,
	exports map[string]any,
) {
	GinkgoHelper()
	builder := r.NewHostModuleBuilder("channels")
	for name, impl := range exports {
		builder = builder.NewFunctionBuilder().WithFunc(impl).Export(name)
	}
	MustSucceed(builder.Instantiate(ctx))
}

var numericTypeNames = []string{
	"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
}

// castGridEntries crosses every numeric operand type with every cast target.
func castGridEntries() []TableEntry {
	entries := make([]TableEntry, 0, len(numericTypeNames)*len(numericTypeNames))
	for _, operand := range numericTypeNames {
		for _, target := range numericTypeNames {
			entries = append(entries, Entry(operand+" to "+target, operand, target))
		}
	}
	return entries
}

// decodeNumeric reads a raw WASM return value as the given Arc numeric type.
func decodeNumeric(typeName string, raw uint64) float64 {
	switch typeName {
	case "f64":
		return math.Float64frombits(raw)
	case "f32":
		return float64(math.Float32frombits(uint32(raw)))
	case "i8":
		return float64(int8(raw))
	case "i16":
		return float64(int16(raw))
	case "i32":
		return float64(int32(raw))
	case "i64":
		return float64(int64(raw))
	case "u8":
		return float64(uint8(raw))
	case "u16":
		return float64(uint16(raw))
	case "u32":
		return float64(uint32(raw))
	default:
		return float64(raw)
	}
}

// callMain instantiates the module of output in r and returns the single result of its
// exported main function.
func callMain(ctx context.Context, r wazero.Runtime, output compiler.Output) uint64 {
	GinkgoHelper()
	mod := MustSucceed(r.Instantiate(ctx, output.WASM))
	main := mod.ExportedFunction("main")
	Expect(main).ToNot(BeNil())
	results := MustSucceed(main.Call(ctx))
	Expect(results).To(HaveLen(1))
	return results[0]
}

var _ = Describe("Compiler", func() {
	var r wazero.Runtime
	BeforeEach(func(ctx SpecContext) {
		r = wazero.NewRuntime(ctx)
	})
	AfterEach(func(ctx SpecContext) {
		Expect(r.Close(ctx)).To(Succeed())
	})

	// expectBody compiles body as the body of a function test and expects test to
	// return expected.
	expectBody := func(ctx SpecContext, body string, expected any) {
		source := fmt.Sprintf(`func test() %s %s`, inferReturnType(expected), body)
		mod := MustSucceed(r.Instantiate(ctx, MustSucceed(compile(ctx, source)).WASM))
		test := mod.ExportedFunction("test")
		Expect(test).ToNot(BeNil())
		results := MustSucceed(test.Call(ctx))
		Expect(results).To(HaveLen(1))
		assertResult(results[0], expected)
	}

	It("Should reject a function that carries no symbol", func(ctx SpecContext) {
		prog := MustSucceed(text.Parse(text.Text{Raw: "func f() i64 { return 1 }"}))
		inter, diag := text.Analyze(ctx, prog, NewRoot(nil))
		Expect(diag).To(HaveNoDiagnostics())
		inter.Functions[0].Symbol = nil
		Expect(compiler.Compile(ctx, inter)).Error().To(MatchError(
			ContainSubstring(`function "f" has no symbol`),
		))
	})

	Describe("Function Execution", func() {
		It("should take one unit of the loop budget on each call", func(
			ctx SpecContext,
		) {
			output := MustSucceed(compile(ctx, `
			func noop() {
			}
			`))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			budget, ok := mod.ExportedGlobal(wasm.LoopBudgetExport).(api.MutableGlobal)
			Expect(ok).To(BeTrue())
			noop := mod.ExportedFunction("noop")
			budget.Set(2)
			MustSucceed(noop.Call(ctx))
			Expect(budget.Get()).To(Equal(uint64(1)))
			Expect(
				noop.Call(ctx),
			).Error().
				To(MatchError(ContainSubstring("unreachable")))
		})

		It("should compile a function that shares the loop budget's name", func(
			ctx SpecContext,
		) {
			output := MustSucceed(compile(ctx, `
			func loop_budget() {
			}
			`))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			MustSucceed(mod.ExportedFunction("loop_budget").Call(ctx))
		})

		It("should execute a function with conditional returns", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func dog() {b i64} i64 {
				a i64 := 2
				if b == a {
					c := 1
					return c
				} else if b > a {
					d := 2
					return d
				}
				return b
			}
			`))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			dog := mod.ExportedFunction("dog")
			Expect(dog).ToNot(BeNil())
			// Test case 1: b == 2 should return 1
			results := MustSucceed(dog.Call(ctx, 2))
			Expect(results).To(ConsistOf(uint64(1)))

			// Test case 2: b > 2 (e.g., 5) should return 2
			results = MustSucceed(dog.Call(ctx, 5))
			Expect(results).To(ConsistOf(uint64(2)))

			// Test case 3: b < 2 (e.g., 1) should return 0 (default/unspecified path)
			results = MustSucceed(dog.Call(ctx, 1))
			Expect(results).To(ConsistOf(uint64(1)))
		})

		It("should execute a simple addition function", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func add() {a i64, b i64} i64 {
				return a + b
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			add := mod.ExportedFunction("add")
			Expect(add).ToNot(BeNil())

			results := MustSucceed(add.Call(ctx, 10, 32))
			Expect(results).To(ConsistOf(uint64(42)))
		})

		It("Should compile a function with an else statement", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func add() {a i64, b i64} i64 {
				if a > 0 {
					return a
				} else {
					return b
				}
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			add := mod.ExportedFunction("add")
			Expect(add).ToNot(BeNil())
			results := MustSucceed(add.Call(ctx, 10, 32))
			Expect(results).To(ConsistOf(uint64(10)))
		})

		It(
			"Should compile nested if-else where all branches return",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func nested() {a i64, b i64} i64 {
				if a > 0 {
					if b > 0 {
						return a + b
					} else {
						return a
					}
				} else {
					if b > 0 {
						return b
					} else {
						return 0
					}
				}
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				nested := mod.ExportedFunction("nested")
				Expect(nested).ToNot(BeNil())

				// Test a > 0, b > 0
				results := MustSucceed(nested.Call(ctx, 10, 5))
				Expect(results).To(ConsistOf(uint64(15)))

				// Test a > 0, b <= 0
				results = MustSucceed(nested.Call(ctx, 10, 0))
				Expect(results).To(ConsistOf(uint64(10)))

				// Test a <= 0, b > 0
				results = MustSucceed(nested.Call(ctx, 0, 5))
				Expect(results).To(ConsistOf(uint64(5)))

				// Test a <= 0, b <= 0
				results = MustSucceed(nested.Call(ctx, 0, 0))
				Expect(results).To(ConsistOf(uint64(0)))
			},
		)

		It(
			"Should compile if-else where only some branches return",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func partial() {a i64, b i64} i64 {
				x i64 := 0
				if a > 0 {
					if b > 0 {
						return a + b
					}
					x = a
				} else {
					x = b
				}
				return x
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				partial := mod.ExportedFunction("partial")
				Expect(partial).ToNot(BeNil())

				// Test early return
				results := MustSucceed(partial.Call(ctx, 10, 5))
				Expect(results).To(ConsistOf(uint64(15)))

				// Test fall-through with a > 0, b <= 0
				results = MustSucceed(partial.Call(ctx, 10, 0))
				Expect(results).To(ConsistOf(uint64(10)))

				// Test fall-through with a <= 0
				results = MustSucceed(partial.Call(ctx, 0, 7))
				Expect(results).To(ConsistOf(uint64(7)))
			},
		)

		It(
			"Should compile deeply nested if-else with all returns",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func deep() {a i64, b i64, c i64} i64 {
				if a > 0 {
					if b > 0 {
						if c > 0 {
							return a + b + c
						} else {
							return a + b
						}
					} else {
						return a
					}
				} else {
					return 0
				}
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				deep := mod.ExportedFunction("deep")
				Expect(deep).ToNot(BeNil())

				// Test all positive
				results := MustSucceed(deep.Call(ctx, 1, 2, 3))
				Expect(results).To(ConsistOf(uint64(6)))

				// Test c <= 0
				results = MustSucceed(deep.Call(ctx, 1, 2, 0))
				Expect(results).To(ConsistOf(uint64(3)))

				// Test b <= 0
				results = MustSucceed(deep.Call(ctx, 1, 0, 3))
				Expect(results).To(ConsistOf(uint64(1)))

				// Test a <= 0
				results = MustSucceed(deep.Call(ctx, 0, 2, 3))
				Expect(results).To(ConsistOf(uint64(0)))
			},
		)

		DescribeTable("should trap when a graph body reaches its end without a return",
			func(ctx SpecContext, body string) {
				g := graph.Graph{Functions: ir.Functions{
					{
						Key:    "partial",
						Inputs: types.Params{{Name: "a", Type: types.I64()}},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: body},
					},
				}}
				inter, diag := graph.Analyze(
					ctx,
					MustSucceed(graph.Parse(g)),
					NewGraphRoot(nil),
				)
				Expect(diag).To(HaveNoDiagnostics())
				output := MustSucceed(compiler.Compile(ctx, inter))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				partial := mod.ExportedFunction("partial")
				Expect(MustSucceed(partial.Call(ctx, 7))).To(ConsistOf(uint64(7)))
				Expect(partial.Call(ctx, 0)).
					Error().To(MatchError(ContainSubstring("unreachable")))
			},
			Entry("a return in an if", "{ if a > 0 { return a } }"),
			Entry("a return in a loop", "{ for a > 0 { return a } }"),
		)

		It("Should compile mixed nested returns with variables", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func mixed() {a i64, b i64} i64 {
				result i64 := 0
				if a > 10 {
					if b > 10 {
						return a * b
					} else {
						result = a
					}
				} else {
					if b > 10 {
						result = b
					} else {
						result = a + b
					}
				}
				return result + 1
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			mixed := mod.ExportedFunction("mixed")
			Expect(mixed).ToNot(BeNil())

			// Test early return
			results := MustSucceed(mixed.Call(ctx, 20, 30))
			Expect(results).To(ConsistOf(uint64(600)))

			// Test a > 10, b <= 10
			results = MustSucceed(mixed.Call(ctx, 20, 5))
			Expect(results).To(ConsistOf(uint64(21)))

			// Test a <= 10, b > 10
			results = MustSucceed(mixed.Call(ctx, 5, 20))
			Expect(results).To(ConsistOf(uint64(21)))

			// Test a <= 10, b <= 10
			results = MustSucceed(mixed.Call(ctx, 5, 3))
			Expect(results).To(ConsistOf(uint64(9)))
		})
	})

	Describe("Function with Input Execution", func() {
		It(
			"Should execute a simple compiled addition function with input",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func add(
				a i64
			) {b i64} i64 {
				return a + b
			}
			`))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				add := mod.ExportedFunction("add")
				Expect(add).ToNot(BeNil())
				results := MustSucceed(add.Call(ctx, 10, 32))
				Expect(results).To(ConsistOf(uint64(42)))
			},
		)
	})

	Describe("Dispatcher Synthetics", func() {
		It("Should evaluate only the branch selected by sel", func(ctx SpecContext) {
			reads := 0
			bindMockChannelModule(ctx, r, map[string]any{
				"read_i64": func(_ context.Context, _ uint32) int64 {
					reads++
					return 40
				},
			})
			resolver := []symbol.Symbol{{
				Name: "count_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   901,
			}}
			prog := MustSucceed(text.Parse(text.Text{Raw: `
			sequence main() {
				r := count_ch + 1
				r = count_ch + 2
			}
			stage {
			    main()
			}`}))
			inter, diag := text.Analyze(ctx, prog, NewRoot(nil, resolver...))
			Expect(diag).To(HaveNoDiagnostics())
			var disp ir.Function
			for _, f := range inter.Functions {
				if strings.HasPrefix(f.Key, ir.DispatcherSyntheticPrefix) {
					disp = f
				}
			}
			Expect(disp.Key).ToNot(BeEmpty(), "expected a dispatcher function")
			Expect(disp.Inputs[0].Name).To(Equal("$sel"))
			output := MustSucceed(compiler.Compile(ctx, inter))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			fn := mod.ExportedFunction(disp.Key)
			Expect(fn).ToNot(BeNil())
			args := make([]uint64, len(disp.Inputs))
			Expect(MustSucceed(fn.Call(ctx, args...))).To(ConsistOf(uint64(41)))
			Expect(reads).To(Equal(1), "only the selected branch may read its channel")
			args[0] = 1
			Expect(MustSucceed(fn.Call(ctx, args...))).To(ConsistOf(uint64(42)))
			args[0] = 9
			Expect(MustSucceed(fn.Call(ctx, args...))).To(ConsistOf(uint64(42)),
				"an out-of-range sel takes the last branch")
		})
	})

	Describe("Channel Operations", func() {
		It(
			"Should compile channel writes with high channel keys",
			func(ctx SpecContext) {
				var writtenValue uint32
				bindMockChannelModule(ctx, r, map[string]any{
					"write_u8": func(_ context.Context, _, val uint32) {
						writtenValue = val
					},
				})

				// Use a high channel key that would cause local index out of bounds
				// if mistakenly used as a WASM local variable index
				resolver := []symbol.Symbol{
					{
						Name: "press_vlv_cmd",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   1048589,
					},
				}

				output := MustSucceed(compileWithHostImports(ctx, `
			func press() {
				press_vlv_cmd = 1
			}
			`, resolver))

				// This instantiation would fail with "unknown local 1048589" if the
				// channel key was used as a local variable index
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				press := mod.ExportedFunction("press")
				Expect(press).ToNot(BeNil())

				MustSucceed(press.Call(ctx))
				Expect(writtenValue).To(Equal(uint32(1)))
			},
		)

		It(
			"Should execute a function with channel read operations",
			func(ctx SpecContext) {
				// Setup channel data
				channelData := map[uint32]int32{0: 42}

				bindMockChannelModule(ctx, r, map[string]any{
					"read_i32": func(_ context.Context, channelID uint32) int32 {
						if val, ok := channelData[channelID]; ok {
							return val
						}
						return 0
					},
				})

				resolver := []symbol.Symbol{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
				}}

				// Compile with host imports enabled
				output := MustSucceed(compileWithHostImports(ctx, `
			func readAndDouble() i32 {
				return sensor * 2
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				readAndDouble := mod.ExportedFunction("readAndDouble")
				Expect(readAndDouble).ToNot(BeNil())

				results := MustSucceed(readAndDouble.Call(ctx))
				Expect(results).To(ConsistOf(uint64(84))) // 42 * 2
			},
		)

		It(
			"Should execute a channel read in a comparison expression",
			func(ctx SpecContext) {
				channelData := map[uint32]int32{0: 50}
				bindMockChannelModule(ctx, r, map[string]any{
					"read_i32": func(_ context.Context, channelID uint32) int32 {
						if val, ok := channelData[channelID]; ok {
							return val
						}
						return 0
					},
				})

				resolver := []symbol.Symbol{{
					Name: "press_pt",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
				}}

				output := MustSucceed(compileWithHostImports(ctx, `
			func checkPressure() bool {
				return press_pt > 1
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				checkPressure := mod.ExportedFunction("checkPressure")
				Expect(checkPressure).ToNot(BeNil())

				results := MustSucceed(checkPressure.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(1))) // 50 > 1

				channelData[0] = 0
				results = MustSucceed(checkPressure.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(0))) // 0 > 1
			},
		)

		It(
			"Should execute multiple channel reads in a boolean expression",
			func(ctx SpecContext) {
				channelData := map[uint32]int32{0: 75}
				bindMockChannelModule(ctx, r, map[string]any{
					"read_i32": func(_ context.Context, channelID uint32) int32 {
						if val, ok := channelData[channelID]; ok {
							return val
						}
						return 0
					},
				})

				resolver := []symbol.Symbol{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
				}}

				output := MustSucceed(compileWithHostImports(ctx, `
			func inRange() bool {
				return sensor > 50 and sensor < 100
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				inRange := mod.ExportedFunction("inRange")
				Expect(inRange).ToNot(BeNil())

				results := MustSucceed(inRange.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(1))) // 75 in (50, 100)

				channelData[0] = 150
				results = MustSucceed(inRange.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(0))) // 150 >= 100

				channelData[0] = 25
				results = MustSucceed(inRange.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(0))) // 25 <= 50
			},
		)

		It("Should compile channel write with expression", func(ctx SpecContext) {
			var writtenKey uint32
			var writtenValue int32
			bindMockChannelModule(ctx, r, map[string]any{
				"write_i32": func(_ context.Context, key uint32, val int32) {
					writtenKey = key
					writtenValue = val
				},
			})

			resolver := []symbol.Symbol{{
				Name: "output_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I32()),
				ID:   999999,
			}}

			output := MustSucceed(compileWithHostImports(ctx, `
			func compute() {x i32} {
				output_ch = x + 10
			}
			`, resolver))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			compute := mod.ExportedFunction("compute")
			Expect(compute).ToNot(BeNil())

			MustSucceed(compute.Call(ctx, 5))
			Expect(writtenKey).To(Equal(uint32(999999)))
			Expect(writtenValue).To(Equal(int32(15)))
		})

		It(
			"Should compile multiple channel writes with different high keys",
			func(ctx SpecContext) {
				writes := make(map[uint32]int32)
				bindMockChannelModule(ctx, r, map[string]any{
					"write_i32": func(_ context.Context, key uint32, val int32) {
						writes[key] = val
					},
				})

				resolver := []symbol.Symbol{
					{
						Name: "ch_a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   1000001,
					},
					{
						Name: "ch_b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   2000002,
					},
					{
						Name: "ch_c",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   3000003,
					},
				}

				output := MustSucceed(compileWithHostImports(ctx, `
			func writeAll() {v i32} {
				ch_a = v
				ch_b = v * 2
				ch_c = v + 100
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				writeAll := mod.ExportedFunction("writeAll")
				Expect(writeAll).ToNot(BeNil())

				MustSucceed(writeAll.Call(ctx, 5))
				Expect(writes[1000001]).To(Equal(int32(5)))
				Expect(writes[2000002]).To(Equal(int32(10)))
				Expect(writes[3000003]).To(Equal(int32(105)))
			},
		)
	})

	Describe("Chan-typed Input Parameter Operations", func() {
		It(
			"Should write to a channel through a chan-typed input param",
			func(ctx SpecContext) {
				var writtenKey uint32
				var writtenValue float32
				bindMockChannelModule(ctx, r, map[string]any{
					"write_f32": func(_ context.Context, key uint32, val float32) {
						writtenKey = key
						writtenValue = val
					},
				})

				resolver := []symbol.Symbol{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   500,
				}}

				output := MustSucceed(compileWithHostImports(ctx, `
			func write_chan() {ch chan f32} {
				ch = 77.0
			}
			func main() {
				write_chan(sensor)
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				MustSucceed(main.Call(ctx))
				Expect(writtenKey).To(Equal(uint32(500)))
				Expect(writtenValue).To(Equal(float32(77.0)))
			},
		)

		It(
			"Should read from a channel through a chan-typed input param",
			func(ctx SpecContext) {
				bindMockChannelModule(ctx, r, map[string]any{
					"read_f64": func(_ context.Context, key uint32) float64 {
						if key == 600 {
							return 42.5
						}
						return 0
					},
				})

				resolver := []symbol.Symbol{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   600,
				}}

				output := MustSucceed(compileWithHostImports(ctx, `
			func read_chan() {ch chan f64} f64 {
				return ch * 2.0
			}
			func main() f64 {
				return read_chan(sensor)
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				results := MustSucceed(main.Call(ctx))
				Expect(results).To(HaveLen(1))
				assertResult(results[0], float64(85.0))
			},
		)

		It(
			"Should write different values to different channels via same function",
			func(ctx SpecContext) {
				writes := make(map[uint32]int32)
				bindMockChannelModule(ctx, r, map[string]any{
					"write_i32": func(_ context.Context, key uint32, val int32) {
						writes[key] = val
					},
				})

				resolver := []symbol.Symbol{
					{
						Name: "ch_a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   700,
					},
					{
						Name: "ch_b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   800,
					},
				}

				output := MustSucceed(compileWithHostImports(ctx, `
			func set_value() {ch chan i32} {
				ch = 33
			}
			func main() {
				set_value(ch_a)
				set_value(ch_b)
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				MustSucceed(main.Call(ctx))
				Expect(writes[700]).To(Equal(int32(33)))
				Expect(writes[800]).To(Equal(int32(33)))
			},
		)

		It(
			"Should read and write through chan-typed input param",
			func(ctx SpecContext) {
				channelData := map[uint32]float64{900: 10.0}
				var writtenKey uint32
				var writtenValue float64
				bindMockChannelModule(ctx, r, map[string]any{
					"read_f64": func(_ context.Context, key uint32) float64 {
						return channelData[key]
					},
					"write_f64": func(_ context.Context, key uint32, val float64) {
						writtenKey = key
						writtenValue = val
					},
				})

				resolver := []symbol.Symbol{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   900,
				}}

				output := MustSucceed(compileWithHostImports(ctx, `
			func double_channel() {ch chan f64} {
				value f64 := ch
				ch = value * 2.0
			}
			func main() {
				double_channel(sensor)
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				MustSucceed(main.Call(ctx))
				Expect(writtenKey).To(Equal(uint32(900)))
				Expect(writtenValue).To(Equal(float64(20.0)))
			},
		)

		It(
			"Should propagate channel writes through multi-level chan param calls",
			func(ctx SpecContext) {
				var writtenKey uint32
				var writtenValue float32
				bindMockChannelModule(ctx, r, map[string]any{
					"write_f32": func(_ context.Context, key uint32, val float32) {
						writtenKey = key
						writtenValue = val
					},
				})

				resolver := []symbol.Symbol{{
					Name: "output",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   1000,
				}}

				output := MustSucceed(compileWithHostImports(ctx, `
			func leaf() {ch chan f32} {
				ch = 88.0
			}
			func middle() {ch chan f32} {
				leaf(ch)
			}
			func main() {
				middle(output)
			}
			`, resolver))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				MustSucceed(main.Call(ctx))
				Expect(writtenKey).To(Equal(uint32(1000)))
				Expect(writtenValue).To(Equal(float32(88.0)))
			},
		)
	})

	Describe("Named Output Routing", func() {
		It("Should compile a debug multi-param function", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func debug() {x i64, y i64} (out i64) {
				out = x + y
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			debug := mod.ExportedFunction("debug")
			Expect(debug).ToNot(BeNil())

			Expect(debug.Call(ctx, 10, 3)).To(BeEmpty())

			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(1)))

			outValue := MustBeOK(mem.ReadUint64Le(0x1008))
			Expect(outValue).To(Equal(uint64(13))) // Should be 10 + 3
		})

		It("Should write an output named output beside another output", func(
			ctx SpecContext,
		) {
			output := MustSucceed(compile(ctx, `
			func split() {x i64} (low i64, output i64) {
				low = x
				output = x * 2
			}
			`))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			Expect(mod.ExportedFunction("split").Call(ctx, 7)).To(BeEmpty())
			mem := mod.Memory()
			Expect(MustBeOK(mem.ReadUint64Le(0x1000))).To(Equal(uint64(3)))
			Expect(MustBeOK(mem.ReadUint64Le(0x1008))).To(Equal(uint64(7)))
			Expect(MustBeOK(mem.ReadUint64Le(0x1010))).To(Equal(uint64(14)))
		})

		It("Should compile a named output that holds a series", func(ctx SpecContext) {
			output := MustSucceed(compile(
				ctx, "func f() (out series i64) {\n\tout = [1, 2]\n}",
			))
			Expect(output.OutputMemoryBases).To(HaveKey("f"))
		})

		It("Should route a compound assignment to a named output", func(
			ctx SpecContext,
		) {
			output := MustSucceed(compile(ctx, `
			func sum() {x i64, y i64} (out i64) {
				out = x
				out += y
			}
			`))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			MustSucceed(mod.ExportedFunction("sum").Call(ctx, 10, 3))
			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(1)))
			outValue := MustBeOK(mem.ReadUint64Le(0x1008))
			Expect(outValue).To(Equal(uint64(13)))
		})

		It("Should route a compound assignment to a named series output", func(
			ctx SpecContext,
		) {
			output := MustSucceed(compile(ctx, `
			func scaled() {x i64} (out series i64) {
				out = [1, 2]
				out *= x
			}
			`))
			seriesState := series.NewProgramState()
			MustSucceed(
				series.NewHost(ctx, r, seriesState, stlstrings.NewProgramState()),
			)
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			MustSucceed(mod.ExportedFunction("scaled").Call(ctx, 3))
			mem := mod.Memory()
			Expect(MustBeOK(mem.ReadUint64Le(0x1000))).To(Equal(uint64(1)))
			out := MustBeOK(seriesState.Get(MustBeOK(mem.ReadUint32Le(0x1008))))
			Expect(out.Unmarshal[int64]()).To(Equal([]int64{3, 6}))
		})

		It("Should read a named output that the function assigned", func(
			ctx SpecContext,
		) {
			output := MustSucceed(compile(ctx, `
			func sum() {x i64, y i64} (out i64, twice i64) {
				out = x + y
				twice = out * 2
			}
			`))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			MustSucceed(mod.ExportedFunction("sum").Call(ctx, 10, 3))
			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(3)))
			outValue := MustBeOK(mem.ReadUint64Le(0x1008))
			Expect(outValue).To(Equal(uint64(13)))
			twiceValue := MustBeOK(mem.ReadUint64Le(0x1010))
			Expect(twiceValue).To(Equal(uint64(26)))
		})

		It("Should compile a basic multi-output function", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func classifier() {value i64} (high i64, low i64) {
				if value > 50 {
					high = value
				} else {
					low = value
				}
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			classifier := mod.ExportedFunction("classifier")
			Expect(classifier).ToNot(BeNil())

			// Call with value > 50 - should set high output
			results := MustSucceed(classifier.Call(ctx, 75))
			Expect(results).To(BeEmpty())

			// Read memory to check outputs
			// Memory layout: [dirty_flags:i64][high:i64][low:i64]
			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(1))) // Bit 0 set (high output)

			highValue := MustBeOK(mem.ReadUint64Le(0x1008))
			Expect(highValue).To(Equal(uint64(75)))

			// Call with value <= 50 - should set low output
			results = MustSucceed(classifier.Call(ctx, 25))
			Expect(results).To(BeEmpty())

			dirtyFlags = MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(2))) // Bit 1 set (low output)

			lowValue := MustBeOK(mem.ReadUint64Le(0x1010))
			Expect(lowValue).To(Equal(uint64(25)))
		})

		It("Should handle conditional output routing", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func router() {x i64, y i64} (sum i64,	diff i64, both i64) {
				if x > y {
					diff = x - y
				} else if x < y {
					diff = y - x
				} else {
					both = x + y
				}
				sum = x + y
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			router := mod.ExportedFunction("router")
			Expect(router).ToNot(BeNil())

			// Test x > y case
			results := MustSucceed(router.Call(ctx, 10, 3))
			Expect(results).To(BeEmpty())

			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags & 1).To(Equal(uint64(1))) // sum set
			Expect(dirtyFlags & 2).To(Equal(uint64(2))) // diff set
			Expect(dirtyFlags & 4).To(Equal(uint64(0))) // both not set

			sumValue := MustBeOK(mem.ReadUint64Le(0x1008))
			Expect(sumValue).To(Equal(uint64(13)))

			diffValue := MustBeOK(mem.ReadUint64Le(0x1010))
			Expect(diffValue).To(Equal(uint64(7)))

			// Test x == y case
			results = MustSucceed(router.Call(ctx, 5, 5))
			Expect(results).To(BeEmpty())

			dirtyFlags = MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags & 1).To(Equal(uint64(1))) // sum set
			Expect(dirtyFlags & 2).To(Equal(uint64(0))) // diff not set
			Expect(dirtyFlags & 4).To(Equal(uint64(4))) // both set

			bothValue := MustBeOK(mem.ReadUint64Le(0x1018))
			Expect(bothValue).To(Equal(uint64(10)))
		})

		It("Should support mixed output types", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func converter() {value i64} (asFloat f64,	asInt i32, original i64) {
				asFloat = 3.14
				asInt = i32(42)
				original = value
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			converter := mod.ExportedFunction("converter")
			Expect(converter).ToNot(BeNil())

			results := MustSucceed(converter.Call(ctx, 100))
			Expect(results).To(BeEmpty())

			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(7))) // All 3 outputs set (bits 0,1,2)

			// Memory layout: [dirty_flags:i64][asFloat:f64][asInt:i32][original:i64]
			floatValue := MustBeOK(mem.ReadFloat64Le(0x1008))
			Expect(floatValue).To(BeNumerically("~", 3.14, 0.01))

			intValue := MustBeOK(mem.ReadUint32Le(0x1010))
			Expect(intValue).To(Equal(uint32(42)))

			originalValue := MustBeOK(mem.ReadUint64Le(0x1014))
			Expect(originalValue).To(Equal(uint64(100)))
		})

		It("Should support multi-output functions", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func divMod() {a i64, b i64} (quotient i64, remainder i64) {
				quotient = a / b
				remainder = a % b
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			divMod := mod.ExportedFunction("divMod")
			Expect(divMod).ToNot(BeNil())
			results := MustSucceed(divMod.Call(ctx, 17, 5))
			Expect(results).To(BeEmpty())

			mem := mod.Memory()
			dirtyFlags := MustBeOK(mem.ReadUint64Le(0x1000))
			Expect(dirtyFlags).To(Equal(uint64(3))) // Both outputs set (bits 0,1)
			quotient := MustBeOK(mem.ReadUint64Le(0x1008))
			Expect(quotient).To(Equal(uint64(3)))
			remainder := MustBeOK(mem.ReadUint64Le(0x1010))
			Expect(remainder).To(Equal(uint64(2)))
		})
		It(
			"Should compile named string output without panicking",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func describe() {x i64} (label str, value i64) {
				label = "result"
				value = x * 2
			}
			`, nil))
				Expect(output.WASM).ToNot(BeEmpty())
			},
		)

		It(
			"Should compute correct memory layout with mixed string and numeric outputs",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func report() {x i64} (name str, count i64, tag str) {
				name = "sensor"
				count = x
				tag = "active"
			}
			`, nil))
				Expect(output.WASM).ToNot(BeEmpty())
				Expect(output.OutputMemoryBases).To(HaveKey("report"))
			},
		)
	})

	Describe("For Loop Locals", func() {
		It(
			"Should compile a function with a for loop and loop variable",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func sumRange() i64 {
				total i64 := 0
				for i := range(5) {
					total = total + i
				}
				return total
			}
			`))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				sumRange := mod.ExportedFunction("sumRange")
				Expect(sumRange).ToNot(BeNil())
				results := MustSucceed(sumRange.Call(ctx))
				Expect(results).To(ConsistOf(uint64(10)))
			},
		)
	})

	Describe("Literal Type Inference", func() {
		It("Should compile integer literal with f32 variable", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func addTwo() {x f32} f32 {
				return x + 2
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			addTwo := mod.ExportedFunction("addTwo")
			Expect(addTwo).ToNot(BeNil())

			// Call with 3.5, expect 5.5
			results := MustSucceed(addTwo.Call(ctx, uint64(math.Float32bits(3.5))))
			// Result should be 5.5 as f32
			Expect(results).To(ConsistOf(uint64(math.Float32bits(5.5))))
		})

		It("Should compile decimal literal with i32 variable", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func compare() {x i32} bool {
				return x > 5.0
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			compare := mod.ExportedFunction("compare")
			Expect(compare).ToNot(BeNil())

			// Test with 10, should return 1 (true)
			results := MustSucceed(compare.Call(ctx, 10))
			Expect(results).To(ConsistOf(uint64(1)))

			// Test with 3, should return 0 (false)
			results = MustSucceed(compare.Call(ctx, 3))
			Expect(results).To(ConsistOf(uint64(0)))
		})

		It(
			"Should compile expression with multiple literals and f32 variable",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func celsiusToFahrenheit() {celsius f32} f32 {
				return celsius * 1.8 + 32
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				celsiusToFahrenheit := mod.ExportedFunction("celsiusToFahrenheit")
				Expect(celsiusToFahrenheit).ToNot(BeNil())

				// Convert 0°C to °F, should be 32°F
				results := MustSucceed(
					celsiusToFahrenheit.Call(ctx, uint64(math.Float32bits(0.0))),
				)
				Expect(results).To(ConsistOf(uint64(math.Float32bits(32.0))))

				// Convert 100°C to °F, should be 212°F
				results = MustSucceed(
					celsiusToFahrenheit.Call(ctx, uint64(math.Float32bits(100.0))),
				)
				Expect(results).To(ConsistOf(uint64(math.Float32bits(212.0))))
			},
		)

		It("Should compile literals in variable declarations", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func calculate() {base f32} f32 {
				multiplier f32 := 2.5
				offset f32 := 10
				return base * multiplier + offset
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			calculate := mod.ExportedFunction("calculate")
			Expect(calculate).ToNot(BeNil())

			// calculate(4.0) = 4.0 * 2.5 + 10 = 20.0
			results := MustSucceed(calculate.Call(ctx, uint64(math.Float32bits(4.0))))
			Expect(results).To(ConsistOf(uint64(math.Float32bits(20.0))))
		})

		It("Should compile literals with i64 variables", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func increment() {x i64} i64 {
				return x + 1
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			increment := mod.ExportedFunction("increment")
			Expect(increment).ToNot(BeNil())

			results := MustSucceed(increment.Call(ctx, 41))
			Expect(results).To(ConsistOf(uint64(42)))
		})

		It(
			"Should compile complex arithmetic with mixed literal types",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func calculate() {a f64, b f64} f64 {
				result f64 := 0
				result = a * 2 + b * 3.5 - 10
				return result
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				calculate := mod.ExportedFunction("calculate")
				Expect(calculate).ToNot(BeNil())

				// calculate(5.0, 2.0) = 5*2 + 2*3.5 - 10 = 10 + 7 - 10 = 7
				results := MustSucceed(calculate.Call(ctx,
					math.Float64bits(5.0),
					math.Float64bits(2.0),
				))
				Expect(results).To(ConsistOf(math.Float64bits(7.0)))
			},
		)

		It("Should compile literals in return statements", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func getConstant() f32 {
				return 3.14159
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			getConstant := mod.ExportedFunction("getConstant")
			Expect(getConstant).ToNot(BeNil())

			results := MustSucceed(getConstant.Call(ctx))
			// Should be approximately 3.14159 as f32
			Expect(results).To(ConsistOf(uint64(math.Float32bits(3.14159))))
		})

		It(
			"Should compile literals with i32 variables in assignments",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func process() {x i32} i32 {
				result i32 := 0
				result = x + 5
				result = result * 2
				return result
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				process := mod.ExportedFunction("process")
				Expect(process).ToNot(BeNil())

				// process(3) = (3 + 5) * 2 = 16
				results := MustSucceed(process.Call(ctx, 3))
				Expect(results).To(ConsistOf(uint64(16)))
			},
		)

		It(
			"Should default integer literals to i64 when unconstrained",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func getAnswer() i64 {
				x := 42
				return x
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				getAnswer := mod.ExportedFunction("getAnswer")
				Expect(getAnswer).ToNot(BeNil())

				results := MustSucceed(getAnswer.Call(ctx))
				Expect(results).To(ConsistOf(uint64(42)))
			},
		)

		It(
			"Should default float literals to f64 when unconstrained",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func getPi() f64 {
				x := 3.14
				return x
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				getPi := mod.ExportedFunction("getPi")
				Expect(getPi).ToNot(BeNil())

				results := MustSucceed(getPi.Call(ctx))
				// 3.14 as f64 bits
				Expect(results).To(ConsistOf(math.Float64bits(3.14)))
			},
		)

		It(
			"Should allow float literals in comparisons with i64",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func isPositive() {x i64} bool {
				return x > 0.0
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				isPositive := mod.ExportedFunction("isPositive")
				Expect(isPositive).ToNot(BeNil())

				// Test positive value
				results := MustSucceed(isPositive.Call(ctx, 50))
				Expect(results).To(ConsistOf(uint64(1)))

				// Test zero
				results = MustSucceed(isPositive.Call(ctx, 0))
				Expect(results).To(ConsistOf(uint64(0)))

				// Test another positive
				results = MustSucceed(isPositive.Call(ctx, 100))
				Expect(results).To(ConsistOf(uint64(1)))
			},
		)

		It(
			"Should allow mixed f32 and integer literal arithmetic",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func scaleAndOffset() {value f32} f32 {
				scale f32 := 2
				offset f32 := 10
				return value * scale + offset
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				scaleAndOffset := mod.ExportedFunction("scaleAndOffset")
				Expect(scaleAndOffset).ToNot(BeNil())

				// scaleAndOffset(5.0) = 5.0 * 2 + 10 = 20.0
				results := MustSucceed(
					scaleAndOffset.Call(ctx, uint64(math.Float32bits(5.0))),
				)
				Expect(results).To(ConsistOf(uint64(math.Float32bits(20.0))))
			},
		)

		It(
			"Should execute complex literal inference with nested operations",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func calculate() {a i32, b i32} i32 {
				threshold i32 := 10
				multiplier i32 := 2
				if a > threshold {
					return a * multiplier + b
				}
				return b
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				calculate := mod.ExportedFunction("calculate")
				Expect(calculate).ToNot(BeNil())

				// Test a > threshold: calculate(15, 5) = 15 * 2 + 5 = 35
				results := MustSucceed(calculate.Call(ctx, 15, 5))
				Expect(results).To(ConsistOf(uint64(35)))

				// Test a <= threshold: calculate(8, 5) = 5
				results = MustSucceed(calculate.Call(ctx, 8, 5))
				Expect(results).To(ConsistOf(uint64(5)))
			},
		)

		It(
			"Should correctly execute signed comparison with negative numbers",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func test() {a i32} bool {
				return a > -10
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				test := mod.ExportedFunction("test")
				Expect(test).ToNot(BeNil())

				// Test: -5 > -10 should be true (signed comparison)
				negFive := int32(-5)
				results := MustSucceed(test.Call(ctx, uint64(uint32(negFive))))
				Expect(results).To(ConsistOf(uint64(1))) // true

				// Test: -15 > -10 should be false
				negFifteen := int32(-15)
				results = MustSucceed(test.Call(ctx, uint64(uint32(negFifteen))))
				Expect(results).To(ConsistOf(uint64(0))) // false
			},
		)

		It(
			"Should infer f32 from conditional return with integer constant and f32 value",
			func(ctx SpecContext) {
				// This tests the regression for SY-3195 Integer constant (0) should be
				// coerced to f32 when mixed with f32 returns
				output := MustSucceed(compile(ctx, `
			func conditionalReturn() {condition u8, value f32} f32 {
				if (condition == 1) {
					return 0    // Integer constant
				}
				return value   // F32 value
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				conditionalReturn := mod.ExportedFunction("conditionalReturn")
				Expect(conditionalReturn).ToNot(BeNil())

				// Test case 1: condition == 1, should return 0.0 (as f32)
				results := MustSucceed(
					conditionalReturn.Call(ctx, 1, uint64(math.Float32bits(42.5))),
				)
				Expect(results).To(ConsistOf(uint64(math.Float32bits(0.0))))

				// Test case 2: condition != 1, should return the f32 value (42.5)
				results = MustSucceed(
					conditionalReturn.Call(ctx, 0, uint64(math.Float32bits(42.5))),
				)
				Expect(results).To(ConsistOf(uint64(math.Float32bits(42.5))))
			},
		)
	})

	DescribeTable("PEMDAS", func(ctx SpecContext, expr string, expected float64) {
		output := MustSucceed(compile(ctx, fmt.Sprintf(`
			func dog() {b i64} f64 {
				return %s
			}`, expr)))
		mod := MustSucceed(r.Instantiate(ctx, output.WASM))
		dog := mod.ExportedFunction("dog")
		Expect(dog).ToNot(BeNil())
		results := MustSucceed(dog.Call(ctx, 2))
		Expect(results).To(HaveLen(1))
		res := results[0]
		Expect(math.Float64frombits(res)).To(Equal(expected))
	},
		// Basic operations
		Entry("Addition", "1.0 + 2.0", 3.0),
		Entry("Subtraction", "5.0 - 3.0", 2.0),
		Entry("Multiplication", "4.0 * 5.0", 20.0),
		Entry("Division", "10.0 / 2.0", 5.0),

		// Multiplication before Addition
		Entry("Multiplication before Addition: 2 + 3 * 4",
			"2.0 + 3.0 * 4.0",
			14.0,
		),
		Entry("Multiplication before Addition: 3 * 4 + 2",
			"3.0 * 4.0 + 2.0",
			14.0,
		),
		Entry("Multiple Multiplications with Addition: 2 * 3 + 4 * 5",
			"2.0 * 3.0 + 4.0 * 5.0",
			26.0,
		),
		Entry("Division before Addition", "10.0 / 2.0 + 3.0", 8.0),
		Entry("Division before Addition", "3.0 + 10.0 / 2.0", 8.0),

		// Multiplication before Subtraction
		Entry("Multiplication before Subtraction: 10 - 2 * 3",
			"10.0 - 2.0 * 3.0",
			4.0, // 10 - 6 = 4
		),
		Entry("Multiplication before Subtraction: 2 * 3 - 4",
			"2.0 * 3.0 - 4.0",
			2.0, // 6 - 4 = 2
		),

		// Division before Subtraction
		Entry("Division before Subtraction: 20 - 10 / 2",
			"20.0 - 10.0 / 2.0",
			15.0, // 20 - 5 = 15
		),
		Entry("Division before Subtraction: 10 / 2 - 3",
			"10.0 / 2.0 - 3.0",
			2.0, // 5 - 3 = 2
		),

		// Left-to-Right Associativity: Addition/Subtraction
		Entry("Left-to-Right Subtraction: 10 - 3 - 2",
			"10.0 - 3.0 - 2.0",
			5.0, // (10 - 3) - 2 = 7 - 2 = 5
		),
		Entry("Left-to-Right Addition: 1 + 2 + 3 + 4",
			"1.0 + 2.0 + 3.0 + 4.0",
			10.0, // ((1 + 2) + 3) + 4 = 10
		),
		Entry("Mixed Addition/Subtraction: 10 + 5 - 3 + 2",
			"10.0 + 5.0 - 3.0 + 2.0",
			14.0, // ((10 + 5) - 3) + 2 = 14
		),

		// Left-to-Right Associativity: Multiplication/Division
		Entry("Left-to-Right Division: 20 / 4 / 2",
			"20.0 / 4.0 / 2.0",
			2.5, // (20 / 4) / 2 = 5 / 2 = 2.5
		),
		Entry("Left-to-Right Multiplication: 2 * 3 * 4",
			"2.0 * 3.0 * 4.0",
			24.0, // (2 * 3) * 4 = 6 * 4 = 24
		),
		Entry("Mixed Multiplication/Division: 100 / 2 * 5 / 10",
			"100.0 / 2.0 * 5.0 / 10.0",
			25.0, // ((100 / 2) * 5) / 10 = (50 * 5) / 10 = 250 / 10 = 25
		),
		Entry("Division then Multiplication (original bug): 1 / 2 * 500",
			"1.0 / 2.0 * 500.0",
			250.0, // (1 / 2) * 500 = 0.5 * 500 = 250
		),

		// Parentheses Override
		Entry("Parentheses force addition before multiplication: (2 + 3) * 4",
			"(2.0 + 3.0) * 4.0",
			20.0, // 5 * 4 = 20
		),
		Entry("Parentheses force addition before division: 20 / (2 + 3)",
			"20.0 / (2.0 + 3.0)",
			4.0, // 20 / 5 = 4
		),
		Entry("Nested Parentheses: ((2 + 3) * 4) - 5",
			"((2.0 + 3.0) * 4.0) - 5.0",
			15.0, // (5 * 4) - 5 = 20 - 5 = 15
		),
		Entry("Multiple Parentheses Groups: (2 + 3) * (4 + 5)",
			"(2.0 + 3.0) * (4.0 + 5.0)",
			45.0, // 5 * 9 = 45
		),

		// Complex Mixed Operations
		Entry("Complex: 2 + 3 * 4 - 5",
			"2.0 + 3.0 * 4.0 - 5.0",
			9.0, // 2 + 12 - 5 = 9
		),
		Entry("Complex: 10 / 2 + 3 * 4 - 1",
			"10.0 / 2.0 + 3.0 * 4.0 - 1.0",
			16.0, // 5 + 12 - 1 = 16
		),
		Entry("Complex: 100 - 20 / 4 + 3 * 2",
			"100.0 - 20.0 / 4.0 + 3.0 * 2.0",
			101.0, // 100 - 5 + 6 = 101
		),
		Entry("Complex: 50 / 10 * 2 + 8 - 3",
			"50.0 / 10.0 * 2.0 + 8.0 - 3.0",
			15.0, // ((50 / 10) * 2) + 8 - 3 = (5 * 2) + 8 - 3 = 10 + 8 - 3 = 15
		),

		// Edge Cases
		Entry("All Additions: 1 + 2 + 3 + 4 + 5",
			"1.0 + 2.0 + 3.0 + 4.0 + 5.0",
			15.0,
		),
		Entry("All Multiplications: 2 * 3 * 4",
			"2.0 * 3.0 * 4.0",
			24.0,
		),
		Entry("Subtraction Chain: 100 - 10 - 5 - 3",
			"100.0 - 10.0 - 5.0 - 3.0",
			82.0, // ((100 - 10) - 5) - 3 = 82
		),
		Entry("Division Chain: 1000 / 10 / 5 / 2",
			"1000.0 / 10.0 / 5.0 / 2.0",
			10.0, // ((1000 / 10) / 5) / 2 = (100 / 5) / 2 = 20 / 2 = 10
		),

		// Realistic Calculations
		Entry("Average: (10 + 20 + 30) / 3",
			"(10.0 + 20.0 + 30.0) / 3.0",
			20.0,
		),
		Entry("Percentage: 200 * 15 / 100",
			"200.0 * 15.0 / 100.0",
			30.0, // (200 * 15) / 100 = 3000 / 100 = 30
		),
		Entry("Temperature Conversion Formula-like: 9 / 5 * 100 + 32",
			"9.0 / 5.0 * 100.0 + 32.0",
			212.0, // ((9 / 5) * 100) + 32 = (1.8 * 100) + 32 = 180 + 32 = 212
		),
	)

	Describe("Logical Short Circuit Execution", func() {
		// A trap on the right operand is the proof: it only fires when the left
		// operand fails to short circuit.
		DescribeTable(
			"should skip the right operand",
			func(ctx SpecContext, body string, expected uint64) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func guard() bool {
				zero := i32(0)
				return %s
			}
			`, body), nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				guard := mod.ExportedFunction("guard")
				Expect(guard).ToNot(BeNil())

				results := MustSucceed(guard.Call(ctx))
				Expect(results).To(ConsistOf(expected))
			},
			Entry("false and", "false and (i32(1) / zero) > i32(0)", uint64(0)),
			Entry("true or", "true or (i32(1) / zero) > i32(0)", uint64(1)),
		)

		DescribeTable(
			"should evaluate the right operand",
			func(ctx SpecContext, body string) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func guard() bool {
				zero := i32(0)
				return %s
			}
			`, body), nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				Expect(
					mod.ExportedFunction("guard").Call(ctx),
				).Error().
					To(MatchError(ContainSubstring("integer divide by zero")))
			},
			Entry("true and", "true and (i32(1) / zero) > i32(0)"),
			Entry("false or", "false or (i32(1) / zero) > i32(0)"),
		)
	})

	Describe("Non-boolean conditions", func() {
		encode := map[string]func(float64) uint64{
			"i64": func(v float64) uint64 { return uint64(int64(v)) },
			"u64": func(v float64) uint64 { return uint64(v) },
			"f32": func(v float64) uint64 { return api.EncodeF32(float32(v)) },
			"f64": api.EncodeF64,
		}
		bodies := map[string]string{
			"if":      "if x { return 1 }\nreturn 0",
			"else if": "if false { return 2 } else if x { return 1 }\nreturn 0",
			"for":     "for x { return 1 }\nreturn 0",
		}
		var (
			typeNames = []string{"i64", "u64", "f32", "f64"}
			stmts     = []string{"if", "else if", "for"}
		)
		entries := make([]TableEntry, 0, len(typeNames)*len(stmts))
		for _, typ := range typeNames {
			for _, stmt := range stmts {
				entries = append(entries, Entry(stmt+" on "+typ, typ, stmt))
			}
		}
		DescribeTable(
			"should be true when the value is not 0",
			func(ctx SpecContext, typ, stmt string) {
				// The analyzer does not warn on the condition of a for loop.
				var warnings []diagnostics.Kind
				if stmt != "for" {
					warnings = append(warnings, codes.TruthyCondition)
				}
				output := MustSucceed(compile(ctx, fmt.Sprintf(
					"func f() {x %s} i32 {\n%s\n}", typ, bodies[stmt],
				), warnings...))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				f := mod.ExportedFunction("f")
				// The bits above an i32 result are undefined.
				call := func(x float64) uint32 {
					GinkgoHelper()
					return uint32(MustSucceed(f.Call(ctx, encode[typ](x)))[0])
				}
				Expect(call(0)).To(Equal(uint32(0)))
				Expect(call(3)).To(Equal(uint32(1)))
			},
			entries,
		)
	})

	Describe("Power Expression Execution", func() {
		BeforeEach(func(ctx SpecContext) {
			bindDefaultModules(ctx, r)
		})

		It("Should execute i32 power: 2^3 = 8", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(2) ^ i32(3)
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(8)))
		})

		It("Should execute i64 power: 2^10 = 1024", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() i64 {
				return 2 ^ 10
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(1024)))
		})

		It("Should execute u32 power: 3^4 = 81", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() u32 {
				return u32(3) ^ u32(4)
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(81)))
		})

		It("Should execute u64 power: 5^3 = 125", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() u64 {
				return u64(5) ^ u64(3)
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(125)))
		})

		It("Should execute f32 power: 2.0^3.0 = 8.0", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() f32 {
				return f32(2.0) ^ f32(3.0)
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(math.Float32bits(8.0))))
		})

		It("Should execute f64 power: 2.5^2.0 = 6.25", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() f64 {
				return 2.5 ^ 2.0
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(math.Float64bits(6.25)))
		})

		It(
			"Should execute right-associative power: 2^3^2 = 2^(3^2) = 2^9 = 512",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(2) ^ i32(3) ^ i32(2)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(ConsistOf(uint64(512)))
			},
		)

		It(
			"Should execute power with higher precedence than addition: 2 + 3^2 = 2 + 9 = 11",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(2) + i32(3) ^ i32(2)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(ConsistOf(uint64(11)))
			},
		)

		DescribeTable(
			"unary minus binds looser than the exponent: -2 ^ 2 is -(2 ^ 2)",
			func(ctx SpecContext, returnType, body string, expected uint64) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func power() %s {
				return %s
			}
			`, returnType, body), nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(ConsistOf(expected))
			},
			Entry("negated power", "i64", "-2 ^ 2", uint64(18446744073709551612)),
			Entry(
				"explicitly negated power",
				"i64",
				"-(2 ^ 2)",
				uint64(18446744073709551612),
			),
			Entry("parenthesized negative base", "i64", "(-2) ^ 2", uint64(4)),
			Entry(
				"negated power i32",
				"i32",
				"-i32(2) ^ i32(2)",
				uint64(4294967292),
			),
			Entry(
				"negated power f64",
				"f64",
				"-2.0 ^ 2.0",
				math.Float64bits(-4.0),
			),
			Entry(
				"negative f64 exponent",
				"f64",
				"2.0 ^ -1.0",
				math.Float64bits(0.5),
			),
		)

		It(
			"Should execute power with parentheses: (2 + 3)^2 = 5^2 = 25",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return (i32(2) + i32(3)) ^ i32(2)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(ConsistOf(uint64(25)))
			},
		)

		It(
			"Should execute power with multiplication: 2 * 3^2 = 2 * 9 = 18",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(2) * i32(3) ^ i32(2)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(ConsistOf(uint64(18)))
			},
		)

		It(
			"Should execute power with variable base and exponent",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() {base i32, exp i32} i32 {
				return base ^ exp
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				// Test 4^3 = 64
				results := MustSucceed(power.Call(ctx, 4, 3))
				Expect(results).To(ConsistOf(uint64(64)))

				// Test 10^2 = 100
				results = MustSucceed(power.Call(ctx, 10, 2))
				Expect(results).To(ConsistOf(uint64(100)))
			},
		)

		DescribeTable(
			"Should convert an exponent of another type to the type of the base",
			func(ctx SpecContext, base, exponent string) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func power() {base %s, exp %s} i64 {
				return i64(base ^ exp)
			}

			func main() i64 {
				return power(2, 3)
			}
			`, base, exponent), nil))
				Expect(int64(callMain(ctx, r, output))).To(Equal(int64(8)))
			},
			Entry("an f64 base and an i64 exponent", "f64", "i64"),
			Entry("an i64 base and an f64 exponent", "i64", "f64"),
			Entry("an f32 base and an f64 exponent", "f32", "f64"),
			Entry("an i64 base and a u8 exponent", "i64", "u8"),
			Entry("an i32 base and an i64 exponent", "i32", "i64"),
		)

		DescribeTable(
			"Should truncate, saturate, or wrap a converted exponent",
			func(ctx SpecContext, base, exponent, args string, expected int64) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func power() {base %s, exp %s} i64 {
				return i64(base ^ exp)
			}

			func main() i64 {
				return power(%s)
			}
			`, base, exponent, args), nil))
				Expect(int64(callMain(ctx, r, output))).To(Equal(expected))
			},
			Entry("a fractional exponent below one", "i64", "f64", "2, 0.5", int64(1)),
			Entry("a fractional exponent above two", "i64", "f64", "2, 2.9", int64(4)),
			Entry("a NaN exponent", "i64", "f64", "2, 0.0 / 0.0", int64(1)),
			Entry(
				"a negative exponent for an unsigned base",
				"u64", "f64", "2, -1.0", int64(1),
			),
			Entry(
				"an exponent out of the range of the base",
				"i32", "i64", "2, 4294967299", int64(8),
			),
		)

		It("Should execute power with zero exponent: 5^0 = 1", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(5) ^ i32(0)
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(1)))
		})

		It("Should execute power with exponent one: 42^1 = 42", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(42) ^ i32(1)
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			power := mod.ExportedFunction("power")
			Expect(power).ToNot(BeNil())

			results := MustSucceed(power.Call(ctx))
			Expect(results).To(ConsistOf(uint64(42)))
		})

		It(
			"Should execute negative base with even exponent: (-2)^4 = 16",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(-2) ^ i32(4)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				// -2^4 = 16 (even exponent, positive result)
				Expect(results).To(ConsistOf(uint64(16)))
			},
		)

		It(
			"Should execute negative base with odd exponent: (-2)^3 = -8",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				return i32(-2) ^ i32(3)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(HaveLen(1))
				// -2^3 = -8 (odd exponent, negative result)
				negEight := int32(-8)
				Expect(results[0]).To(Equal(uint64(uint32(negEight))))
			},
		)

		It(
			"Should execute fractional f64 power: 27.0^(1.0/3.0) ≈ 3.0",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f64 {
				return 27.0 ^ (1.0 / 3.0)
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(HaveLen(1))
				// Cube root of 27 is 3.0
				result := math.Float64frombits(results[0])
				Expect(result).To(BeNumerically("~", 3.0, 0.0001))
			},
		)

		It(
			"Should execute negative fractional f64 power: 0.5^(-1.0) = 2.0",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f64 {
				return 0.5 ^ -1.0
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				// 0.5^(-1) = 1/0.5 = 2.0
				Expect(results).To(ConsistOf(math.Float64bits(2.0)))
			},
		)
	})

	Describe("Power operator with literal type inference (SY-3207)", func() {
		BeforeEach(func(ctx SpecContext) {
			bindDefaultModules(ctx, r)
		})

		It(
			"Should execute f32 variable with integer literal: x^2",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f32 {
				x f32 := 3.0
				return x ^ 2
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				// 3.0^2 = 9.0
				Expect(results).To(ConsistOf(uint64(math.Float32bits(9.0))))
			},
		)

		It(
			"Should execute f64 variable with integer literal: x^3",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f64 {
				x f64 := 2.0
				return x ^ 3
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				// 2.0^3 = 8.0
				Expect(results).To(ConsistOf(math.Float64bits(8.0)))
			},
		)

		It(
			"Should execute i32 variable with integer literal: x^2",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() i32 {
				x i32 := 5
				return x ^ 2
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(HaveLen(1))
				// 5^2 = 25
				Expect(int32(results[0])).To(Equal(int32(25)))
			},
		)

		It(
			"Should execute f32 with float literal exponent: x^2.5",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f32 {
				x f32 := 4.0
				return x ^ 2.5
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(HaveLen(1))
				// 4.0^2.5 = 32.0
				result := math.Float32frombits(uint32(results[0]))
				Expect(result).To(BeNumerically("~", 32.0, 0.0001))
			},
		)

		It(
			"Should execute complex expression with power and literals: 2 * x^2 + 3",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f32 {
				x f32 := 3.0
				return 2 * x ^ 2 + 3
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(HaveLen(1))
				// 2 * 3.0^2 + 3 = 2 * 9.0 + 3 = 21.0
				result := math.Float32frombits(uint32(results[0]))
				Expect(result).To(BeNumerically("~", 21.0, 0.0001))
			},
		)

		It(
			"Should execute chained power with literals: x^2^3",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func power() f32 {
				x f32 := 2.0
				return x ^ 2 ^ 3
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				power := mod.ExportedFunction("power")
				Expect(power).ToNot(BeNil())

				results := MustSucceed(power.Call(ctx))
				Expect(results).To(HaveLen(1))
				// 2.0^(2^3) = 2.0^8 = 256.0
				result := math.Float32frombits(uint32(results[0]))
				Expect(result).To(BeNumerically("~", 256.0, 0.0001))
			},
		)
	})

	Describe("Integer width", func() {
		BeforeEach(func(ctx SpecContext) {
			bindDefaultModules(ctx, r)
		})

		narrowResult := func(ctx SpecContext, body string, expected float64) {
			source := "func test() i64 " + body
			output := MustSucceed(compileWithHostImports(ctx, source, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			test := mod.ExportedFunction("test")
			Expect(test).ToNot(BeNil())
			results := MustSucceed(test.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(decodeNumeric("i64", results[0])).To(Equal(expected))
		}

		DescribeTable("arithmetic should wrap to the width of the type",
			narrowResult,
			Entry("u8 subtract below zero", `{
				n u8 := 0
				return i64(n - 1)
			}`, float64(255)),
			Entry("u8 add above the maximum", `{
				n u8 := 255
				return i64(n + 1)
			}`, float64(0)),
			Entry("u8 add two variables", `{
				a u8 := 200
				b u8 := 100
				return i64(a + b)
			}`, float64(44)),
			Entry("u8 multiply", `{
				n u8 := 16
				return i64(n * n)
			}`, float64(0)),
			Entry("u8 negate", `{
				n u8 := 1
				return i64(-n)
			}`, float64(255)),
			Entry("u8 compound add", `{
				n u8 := 255
				n += 1
				return i64(n)
			}`, float64(0)),
			Entry("u8 compound subtract", `{
				n u8 := 0
				n -= 1
				return i64(n)
			}`, float64(255)),
			Entry("u8 in range", `{
				n u8 := 100
				return i64(n + 100)
			}`, float64(200)),
			Entry("u16 subtract below zero", `{
				n u16 := 0
				return i64(n - 1)
			}`, float64(65535)),
			Entry("u16 add above the maximum", `{
				n u16 := 65535
				return i64(n + 1)
			}`, float64(0)),
			Entry("u16 multiply", `{
				n u16 := 300
				return i64(n * n)
			}`, float64(24464)),
			Entry("u16 compound multiply", `{
				n u16 := 300
				n *= 300
				return i64(n)
			}`, float64(24464)),
			Entry("u16 in range", `{
				n u16 := 30000
				return i64(n + 30000)
			}`, float64(60000)),
			Entry("i8 subtract below zero", `{
				n i8 := 0
				return i64(n - 1)
			}`, float64(-1)),
			Entry("i8 add above the maximum", `{
				n i8 := 127
				return i64(n + 1)
			}`, float64(-128)),
			Entry("i8 subtract below the minimum", `{
				n i8 := -127
				return i64(n - 2)
			}`, float64(127)),
			Entry("i8 multiply", `{
				n i8 := 100
				return i64(n * 2)
			}`, float64(-56)),
			Entry("i8 negate the minimum", `{
				n i8 := -127
				m i8 := n - 1
				return i64(-m)
			}`, float64(-128)),
			Entry("i8 divide the minimum by -1", `{
				n i8 := -127
				m i8 := n - 1
				d i8 := -1
				return i64(m / d)
			}`, float64(-128)),
			Entry("i8 compound add", `{
				n i8 := 127
				n += 1
				return i64(n)
			}`, float64(-128)),
			Entry("i8 in range", `{
				n i8 := -100
				return i64(n + 50)
			}`, float64(-50)),
			Entry("i16 add above the maximum", `{
				n i16 := 32767
				return i64(n + 1)
			}`, float64(-32768)),
			Entry("i16 subtract below the minimum", `{
				n i16 := -32767
				return i64(n - 2)
			}`, float64(32767)),
			Entry("i16 multiply", `{
				n i16 := 1000
				return i64(n * 40)
			}`, float64(-25536)),
			Entry("i16 in range", `{
				n i16 := -1000
				return i64(n * 30)
			}`, float64(-30000)),
			Entry("u32 subtract below zero", `{
				n u32 := 0
				return i64(n - 1)
			}`, float64(4294967295)),
			Entry("i32 add above the maximum", `{
				n i32 := 2147483647
				return i64(n + 1)
			}`, float64(-2147483648)),
		)

		DescribeTable("an integer literal should compile at the bounds of its type",
			narrowResult,
			Entry("i8 minimum", `{
				x i8 := -128
				return i64(x)
			}`, float64(-128)),
			Entry("i32 minimum", `{
				x i32 := -2147483648
				return i64(x)
			}`, float64(-2147483648)),
			Entry("i64 minimum", `{
				x i64 := -9223372036854775808
				return x
			}`, float64(math.MinInt64)),
			Entry("u64 maximum", `{
				x u64 := 18446744073709551615
				return i64(x)
			}`, float64(-1)),
		)

		DescribeTable("a negated literal should wrap in an unsigned cast",
			narrowResult,
			Entry("u8", `{
				return i64(u8(-1))
			}`, float64(255)),
			Entry("u32", `{
				return i64(u32(-1))
			}`, float64(4294967295)),
			Entry("u64", `{
				return i64(u64(-1))
			}`, float64(-1)),
		)

		DescribeTable("a stepped range loop should end at the bound of the type",
			narrowResult,
			Entry("u8 to the maximum", `{
				count i64 := 0
				for i := range(u8(0), u8(255), u8(2)) {
					count += 1
				}
				return count
			}`, float64(128)),
			Entry("u16 to the maximum", `{
				count i64 := 0
				for i := range(u16(0), u16(65535), u16(30000)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i8 to the maximum", `{
				count i64 := 0
				for i := range(i8(0), i8(127), i8(10)) {
					count += 1
				}
				return count
			}`, float64(13)),
			Entry("i8 with a negative step", `{
				count i64 := 0
				for i := range(i8(0), i8(-125), i8(-10)) {
					count += 1
				}
				return count
			}`, float64(13)),
			Entry("i16 to the maximum", `{
				count i64 := 0
				for i := range(i16(0), i16(32767), i16(10000)) {
					count += 1
				}
				return count
			}`, float64(4)),
			Entry("i16 with a negative step", `{
				count i64 := 0
				for i := range(i16(0), i16(-32000), i16(-10000)) {
					count += 1
				}
				return count
			}`, float64(4)),
			Entry("i32 to the maximum", `{
				count i64 := 0
				for i := range(i32(0), i32(2147483647), i32(1000000000)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i32 with a negative step", `{
				count i64 := 0
				for i := range(i32(0), i32(-2147483647), i32(-1000000000)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("u32 to the maximum", `{
				count i64 := 0
				for i := range(u32(0), u32(4294967295), u32(2000000000)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i64 to the maximum", `{
				count i64 := 0
				for i := range(0, 9223372036854775807, 4000000000000000000) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i64 with a negative step", `{
				count i64 := 0
				for i := range(0, -9223372036854775807, -4000000000000000000) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("u64 to the maximum", `{
				count i64 := 0
				limit u64 := 0
				limit -= 1
				for i := range(u64(0), limit, u64(8000000000000000000)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i8 across the full range", `{
				count i64 := 0
				for i := range(i8(-127), i8(127), i8(100)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i32 across the full range", `{
				count i64 := 0
				for i := range(i32(-2147483647), i32(2147483647), i32(2000000000)) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("i64 across the full range", `{
				count i64 := 0
				for i := range(-9223372036854775807, 9223372036854775807, 9000000000000000000) {
					count += 1
				}
				return count
			}`, float64(3)),
			Entry("step that lands on the limit", `{
				count i64 := 0
				for i := range(0, 10, 5) {
					count += 1
				}
				return count
			}`, float64(2)),
			Entry("step that passes the limit", `{
				count i64 := 0
				for i := range(0, 10, 3) {
					count += 1
				}
				return count
			}`, float64(4)),
			Entry("step larger than the range", `{
				count i64 := 0
				for i := range(0, 10, 100) {
					count += 1
				}
				return count
			}`, float64(1)),
			Entry("negative step that lands on the limit", `{
				count i64 := 0
				for i := range(10, 0, -5) {
					count += 1
				}
				return count
			}`, float64(2)),
			Entry("negative step larger than the range", `{
				count i64 := 0
				for i := range(5, 0, -100) {
					count += 1
				}
				return count
			}`, float64(1)),
			Entry("empty range with a step", `{
				count i64 := 0
				for i := range(10, 0, 2) {
					count += 1
				}
				return count
			}`, float64(0)),
			Entry("u8 loop variable keeps its value", `{
				total i64 := 0
				for i := range(u8(0), u8(255), u8(2)) {
					total += i64(i)
				}
				return total
			}`, float64(16256)),
			Entry("i8 loop variable keeps its value", `{
				total i64 := 0
				for i := range(i8(0), i8(-125), i8(-10)) {
					total += i64(i)
				}
				return total
			}`, float64(-780)),
		)

		DescribeTable("an integer cast should wrap to the width of the target",
			narrowResult,
			Entry("i32 above the range to u8", `{
				x i32 := 300
				return i64(u8(x))
			}`, float64(44)),
			Entry("negative i32 to u8", `{
				x i32 := -1
				return i64(u8(x))
			}`, float64(255)),
			Entry("i32 to i8", `{
				x i32 := 200
				return i64(i8(x))
			}`, float64(-56)),
			Entry("i32 to u16", `{
				x i32 := 70000
				return i64(u16(x))
			}`, float64(4464)),
			Entry("i32 to i16", `{
				x i32 := 40000
				return i64(i16(x))
			}`, float64(-25536)),
			Entry("i64 to u8", `{
				x i64 := 300
				return i64(u8(x))
			}`, float64(44)),
			Entry("i64 to i16", `{
				x i64 := 40000
				return i64(i16(x))
			}`, float64(-25536)),
			Entry("u16 to u8", `{
				x u16 := 300
				return i64(u8(x))
			}`, float64(44)),
			Entry("u8 to i8", `{
				x u8 := 200
				return i64(i8(x))
			}`, float64(-56)),
			Entry("negative i8 to u8", `{
				x i8 := -1
				return i64(u8(x))
			}`, float64(255)),
			Entry("negative i8 to u16", `{
				x i8 := -1
				return i64(u16(x))
			}`, float64(65535)),
			Entry("u8 to u16 keeps the value", `{
				x u8 := 200
				return i64(u16(x))
			}`, float64(200)),
			Entry("i8 to i16 keeps the value", `{
				x i8 := -5
				return i64(i16(x))
			}`, float64(-5)),
			Entry("i32 in range to u8", `{
				x i32 := 42
				return i64(u8(x))
			}`, float64(42)),
		)

		DescribeTable("a narrow value should match the spec in an expression",
			narrowResult,
			Entry("i8 cast of 200 is negative", `{
				x i32 := 200
				if i8(x) < 0 {
					return 1
				}
				return 0
			}`, float64(1)),
			Entry("i8 cast of 200 is negative through a variable", `{
				x i32 := 200
				y i8 := i8(x)
				if y < 0 {
					return 1
				}
				return 0
			}`, float64(1)),
			Entry("i8 cast of 200 is -56", `{
				x i32 := 200
				return i64(i8(x))
			}`, float64(-56)),
			Entry("i8 cast of 200 is -56 through a variable", `{
				x i32 := 200
				y i8 := i8(x)
				return i64(y)
			}`, float64(-56)),
			Entry("u8 255 plus 1 divided by 2 is 0", `{
				x u8 := 255
				return i64((x + 1) / 2)
			}`, float64(0)),
			Entry("u8 255 plus 1 divided by 2 is 0 through a variable", `{
				x u8 := 255
				y u8 := x + 1
				return i64(y / 2)
			}`, float64(0)),
			Entry("i8 minimum negated is not positive", `{
				x i8 := -127
				y i8 := x - 1
				if -y > 0 {
					return 1
				}
				return 0
			}`, float64(0)),
			Entry("i8 minimum negated is not positive through a variable", `{
				x i8 := -127
				y i8 := x - 1
				z i8 := -y
				if z > 0 {
					return 1
				}
				return 0
			}`, float64(0)),
			Entry("i8 minimum negated is -128", `{
				x i8 := -127
				y i8 := x - 1
				return i64(-y)
			}`, float64(-128)),
			Entry("i8 minimum negated is -128 through a variable", `{
				x i8 := -127
				y i8 := x - 1
				z i8 := -y
				return i64(z)
			}`, float64(-128)),
			Entry("i8 cast of an i64 511 is -1", `{
				x i64 := 511
				return i64(i8(x))
			}`, float64(-1)),
			Entry("i8 cast of an i64 511 is -1 through a variable", `{
				x i64 := 511
				y i8 := i8(x)
				return i64(y)
			}`, float64(-1)),
			Entry("i16 cast of 40000 is negative", `{
				x i32 := 40000
				if i16(x) < 0 {
					return 1
				}
				return 0
			}`, float64(1)),
			Entry("i16 cast of 40000 is negative through a variable", `{
				x i32 := 40000
				y i16 := i16(x)
				if y < 0 {
					return 1
				}
				return 0
			}`, float64(1)),
			Entry("i16 cast of 40000 is -25536", `{
				x i32 := 40000
				return i64(i16(x))
			}`, float64(-25536)),
			Entry("i16 cast of 40000 is -25536 through a variable", `{
				x i32 := 40000
				y i16 := i16(x)
				return i64(y)
			}`, float64(-25536)),
			Entry("u16 65535 plus 1 divided by 2 is 0", `{
				x u16 := 65535
				return i64((x + 1) / 2)
			}`, float64(0)),
			Entry("u16 65535 plus 1 divided by 2 is 0 through a variable", `{
				x u16 := 65535
				y u16 := x + 1
				return i64(y / 2)
			}`, float64(0)),
			Entry("i16 minimum negated is not positive", `{
				x i16 := -32767
				y i16 := x - 1
				if -y > 0 {
					return 1
				}
				return 0
			}`, float64(0)),
			Entry("i16 minimum negated is not positive through a variable", `{
				x i16 := -32767
				y i16 := x - 1
				z i16 := -y
				if z > 0 {
					return 1
				}
				return 0
			}`, float64(0)),
			Entry("i16 minimum negated is -32768", `{
				x i16 := -32767
				y i16 := x - 1
				return i64(-y)
			}`, float64(-32768)),
			Entry("i16 minimum negated is -32768 through a variable", `{
				x i16 := -32767
				y i16 := x - 1
				z i16 := -y
				return i64(z)
			}`, float64(-32768)),
			Entry("i16 cast of an i64 131071 is -1", `{
				x i64 := 131071
				return i64(i16(x))
			}`, float64(-1)),
			Entry("i16 cast of an i64 131071 is -1 through a variable", `{
				x i64 := 131071
				y i16 := i16(x)
				return i64(y)
			}`, float64(-1)),
		)

		DescribeTable(
			"a narrow value should match the spec in a named output",
			func(
				ctx SpecContext,
				param, outType, body string,
				arg uint64,
				expected int64,
			) {
				source := fmt.Sprintf(
					`func test() {%s} (out %s) {%s}`, param, outType, body,
				)
				output := MustSucceed(compileWithHostImports(ctx, source, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				MustSucceed(mod.ExportedFunction("test").Call(ctx, arg))
				var (
					mem    = mod.Memory()
					offset = output.OutputMemoryBases["test"] + 8
					actual int64
				)
				switch outType {
				case "u8":
					actual = int64(MustBeOK(mem.ReadByte(offset)))
				case "u16":
					actual = int64(MustBeOK(mem.ReadUint16Le(offset)))
				default:
					actual = int64(MustBeOK(mem.ReadUint64Le(offset)))
				}
				Expect(actual).To(Equal(expected))
			},
			Entry("i8 cast of 200 is negative", "x i32", "i64", `
					out = 0
					if i8(x) < 0 {
						out = 1
					}
			`, api.EncodeI32(200), int64(1)),
			Entry("i8 cast of 200 is -56", "x i32", "i64", `
					out = i64(i8(x))
			`, api.EncodeI32(200), int64(-56)),
			Entry("u8 255 plus 1 divided by 2 is 0", "x u8", "i64", `
					out = i64((x + 1) / 2)
			`, api.EncodeI32(255), int64(0)),
			Entry("u8 255 plus 1 divided by 2 is 0 in a u8 output", "x u8", "u8", `
					out = (x + 1) / 2
			`, api.EncodeI32(255), int64(0)),
			Entry("i8 minimum negated is not positive", "x i8", "i64", `
					out = 0
					if -x > 0 {
						out = 1
					}
			`, api.EncodeI32(-128), int64(0)),
			Entry("i8 minimum negated is -128", "x i8", "i64", `
					out = i64(-x)
			`, api.EncodeI32(-128), int64(-128)),
			Entry("i8 cast of an i64 511 is -1", "x i64", "i64", `
					out = i64(i8(x))
			`, api.EncodeI64(511), int64(-1)),
			Entry("i16 cast of 40000 is negative", "x i32", "i64", `
					out = 0
					if i16(x) < 0 {
						out = 1
					}
			`, api.EncodeI32(40000), int64(1)),
			Entry("i16 cast of 40000 is -25536", "x i32", "i64", `
					out = i64(i16(x))
			`, api.EncodeI32(40000), int64(-25536)),
			Entry("u16 65535 plus 1 divided by 2 is 0", "x u16", "i64", `
					out = i64((x + 1) / 2)
			`, api.EncodeI32(65535), int64(0)),
			Entry(
				"u16 65535 plus 1 divided by 2 is 0 in a u16 output",
				"x u16",
				"u16",
				`
					out = (x + 1) / 2
			`,
				api.EncodeI32(65535),
				int64(0),
			),
			Entry("i16 minimum negated is not positive", "x i16", "i64", `
					out = 0
					if -x > 0 {
						out = 1
					}
			`, api.EncodeI32(-32768), int64(0)),
			Entry("i16 minimum negated is -32768", "x i16", "i64", `
					out = i64(-x)
			`, api.EncodeI32(-32768), int64(-32768)),
			Entry("i16 cast of an i64 131071 is -1", "x i64", "i64", `
					out = i64(i16(x))
			`, api.EncodeI64(131071), int64(-1)),
		)

		DescribeTable("a negated literal should fit the minimum of its type",
			narrowResult,
			Entry("i16 declaration", `{
				x i16 := -32768
				return i64(x)
			}`, float64(math.MinInt16)),
			Entry("i8 cast", `{
				return i64(i8(-128))
			}`, float64(math.MinInt8)),
			Entry("i8 operand", `{
				n i8 := 1
				return i64(-128 + n)
			}`, float64(-127)),
		)

		DescribeTable("a float cast should saturate at the bounds of the target",
			narrowResult,
			Entry("f64 above the range to u8", `{
				x f64 := 300.0
				return i64(u8(x))
			}`, float64(255)),
			Entry("negative f64 to u8", `{
				x f64 := -5.0
				return i64(u8(x))
			}`, float64(0)),
			Entry("f64 above the range to i8", `{
				x f64 := 200.0
				return i64(i8(x))
			}`, float64(127)),
			Entry("f64 below the range to i8", `{
				x f64 := -200.0
				return i64(i8(x))
			}`, float64(-128)),
			Entry("f64 above the range to u16", `{
				x f64 := 70000.0
				return i64(u16(x))
			}`, float64(65535)),
			Entry("f64 below the range to i16", `{
				x f64 := -40000.0
				return i64(i16(x))
			}`, float64(-32768)),
			Entry("f32 above the range to u8", `{
				x f32 := 300.0
				return i64(u8(x))
			}`, float64(255)),
			Entry("f32 below the range to i8", `{
				x f32 := -200.0
				return i64(i8(x))
			}`, float64(-128)),
			Entry("f64 in range to u8 truncates", `{
				x f64 := 42.9
				return i64(u8(x))
			}`, float64(42)),
			Entry("f64 in range to i8 truncates", `{
				x f64 := -42.9
				return i64(i8(x))
			}`, float64(-42)),
			Entry("f64 above the range to i32", `{
				x f64 := 10000000000.0
				return i64(i32(x))
			}`, float64(math.MaxInt32)),
			Entry("negative f64 to u32", `{
				x f64 := -5.0
				return i64(u32(x))
			}`, float64(0)),
			Entry("f64 below the range to i64", `{
				x f64 := -100000000000000000000.0
				return i64(x)
			}`, float64(math.MinInt64)),
			Entry("f32 above the range to i32", `{
				x f32 := 10000000000.0
				return i64(i32(x))
			}`, float64(math.MaxInt32)),
		)
	})

	Describe("Cast of a mixed expression (SY-5167)", func() {
		BeforeEach(func(ctx SpecContext) {
			bindDefaultModules(ctx, r)
		})

		DescribeTable("should compile the loop variable at its own width",
			func(ctx SpecContext, r64 float64) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func taylor(r f64) f64 {
				term := r
				for n := range(1, 8) {
					term = term * r / f64((2 * n) * (2 * n + 1))
				}
				return term
			}
			`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				taylor := mod.ExportedFunction("taylor")
				Expect(taylor).ToNot(BeNil())
				results := MustSucceed(taylor.Call(ctx, math.Float64bits(r64)))
				Expect(results).To(HaveLen(1))
				// r^8 / 15!
				expected := math.Pow(r64, 8) / 1307674368000.0
				result := math.Float64frombits(results[0])
				Expect(result).To(BeNumerically("~", expected, expected*1e-9))
			},
			Entry("r = 1", 1.0),
			Entry("r = 2", 2.0),
			Entry("r = 0.5", 0.5),
		)

		castLiteralFirst := func(ctx SpecContext, operand, target string) {
			output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func test() %s {
				n %s := 7
				return %s(2 * n + 1)
			}
			`, target, operand, target), nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			test := mod.ExportedFunction("test")
			Expect(test).ToNot(BeNil())
			results := MustSucceed(test.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(decodeNumeric(target, results[0])).To(BeNumerically("==", 15))
		}

		DescribeTable("should cast a literal-first expression from every operand type",
			castLiteralFirst,
			castGridEntries(),
		)

		DescribeTable("should keep the operand's arithmetic inside the cast",
			func(ctx SpecContext, target, body string, expected float64) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func test() %s %s
			`, target, body), nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				test := mod.ExportedFunction("test")
				Expect(test).ToNot(BeNil())
				results := MustSucceed(test.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(decodeNumeric(target, results[0])).To(
					BeNumerically("~", expected, 1e-9),
				)
			},
			Entry("i64 literal first to f64", "f64", `{
				n i64 := 7
				return f64(2 * n)
			}`, float64(14)),
			Entry("i64 integer division survives a f64 cast", "f64", `{
				n i64 := 7
				return f64(15 / n)
			}`, 2.0),
			Entry("u8 operand wraps before a f64 cast", "f64", `{
				n u8 := 200
				return f64(100 + n)
			}`, float64(44)),
			Entry("i64 operand narrowed to i32", "i32", `{
				n i64 := 7
				return i32(2 * n)
			}`, float64(14)),
			Entry("i32 operand widened to i64", "i64", `{
				n i32 := 7
				return i64(3 * n + 1)
			}`, float64(22)),
			Entry("i16 operand wraps before an i64 cast", "i64", `{
				n i16 := 1000
				return i64(40 * n)
			}`, float64(-25536)),
			Entry("u8 operand wraps before an i32 cast", "i32", `{
				n u8 := 200
				return i32(100 + n)
			}`, float64(44)),
			Entry("u32 operand extends unsigned to i64", "i64", `{
				n u32 := 4000000000
				return i64(1 + n)
			}`, float64(4000000001)),
			Entry("f64 product truncated to i64", "i64", `{
				n f64 := 2.5
				return i64(3 * n)
			}`, float64(7)),
			Entry("f32 product truncated to i32", "i32", `{
				n f32 := 0.5
				return i32(9 * n)
			}`, float64(4)),
			Entry("u16 integer division survives a f32 cast", "f32", `{
				n u16 := 7
				return f32(15 / n)
			}`, 2.0),
			Entry("i32 subtraction then float division", "f64", `{
				n i32 := 3
				return f64(10 - n) / 4
			}`, 1.75),
			Entry("i8 modulo to u8", "u8", `{
				n i8 := 5
				return u8(17 % n)
			}`, float64(2)),
			Entry("u64 large product to f64", "f64", `{
				n u64 := 4000000000
				return f64(3 * n)
			}`, float64(12000000000)),
			Entry("f32 product promoted to f64", "f64", `{
				n f32 := 0.5
				return f64(3 * n)
			}`, 1.5),
			Entry("f64 product truncated to i16", "i16", `{
				n f64 := 2.5
				return i16(3 * n)
			}`, float64(7)),
			Entry("f32 product truncated to u32", "u32", `{
				n f32 := 0.5
				return u32(9 * n)
			}`, float64(4)),
			Entry("negative literal first to f64", "f64", `{
				n i64 := 7
				return f64(-2 * n)
			}`, float64(-14)),
			Entry("loop variable nested product to f64", "f64", `{
				acc := 0.0
				for n := range(1, 4) {
					acc = acc + f64((2 * n) * (2 * n + 1))
				}
				return acc
			}`, float64(6+20+42)),
			Entry("loop variable nested product to i32", "i32", `{
				acc i32 := 0
				for n := range(1, 4) {
					acc = acc + i32((2 * n) * (2 * n + 1))
				}
				return acc
			}`, float64(6+20+42)),
			Entry("loop variable nested product to i64", "i64", `{
				acc i64 := 0
				for n := range(1, 4) {
					acc = acc + i64((2 * n) * (2 * n + 1))
				}
				return acc
			}`, float64(6+20+42)),
		)
	})

	Describe("Series Operations", func() {
		BeforeEach(func(ctx SpecContext) {
			bindDefaultModules(ctx, r)
		})

		DescribeTable("basic series operations",
			expectBody,
			// Series creation and indexing
			Entry("create and index series literal", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				return s[2]
			}`, 3.0),

			// Series-scalar arithmetic (f64)
			Entry("series-scalar add f64", `{
				s series f64 := [10.0, 20.0, 30.0]
				t series f64 := s + 5.0
				return t[1]
			}`, 25.0),
			Entry("series-scalar sub f64", `{
				s series f64 := [10.0, 20.0, 30.0]
				t series f64 := s - 5.0
				return t[0]
			}`, 5.0),
			Entry("series-scalar mul f64", `{
				s series f64 := [2.0, 3.0, 4.0]
				t series f64 := s * 10.0
				return t[0]
			}`, 20.0),
			Entry("series-scalar div f64", `{
				s series f64 := [100.0, 200.0, 300.0]
				t series f64 := s / 10.0
				return t[2]
			}`, 30.0),
			Entry("series-scalar mod f64", `{
				s series f64 := [10.5, 21.5]
				t series f64 := s % 4.0
				return t[0]
			}`, 2.5),

			// Series-scalar comparison
			Entry("series-scalar greater than f64", `{
				s series f64 := [1.0, 2.0, 3.0]
				m := s > 2.0
				return m[2]
			}`, true),
			Entry("series-scalar less or equal i64", `{
				s series i64 := [1, 2, 3]
				m := s <= 1
				return m[1]
			}`, false),
			Entry("series-scalar equal i64", `{
				s series i64 := [1, 2, 3]
				m := s == 2
				return m[1]
			}`, true),
			Entry("series-scalar not equal i64", `{
				s series i64 := [1, 2, 3]
				m := s != 2
				return m[1]
			}`, false),

			Entry("scalar-series less than f64", `{
				s series f64 := [1.0, 2.0, 3.0]
				m := 2.0 < s
				return m[2]
			}`, true),
			Entry("scalar-series less than f64 false", `{
				s series f64 := [1.0, 2.0, 3.0]
				m := 2.0 < s
				return m[1]
			}`, false),
			Entry("scalar-series equal i64", `{
				s series i64 := [1, 2, 3]
				m := 2 == s
				return m[1]
			}`, true),

			// Series-series arithmetic (f64)
			Entry("series-series add f64", `{
				a series f64 := [1.0, 2.0, 3.0]
				b series f64 := [10.0, 20.0, 30.0]
				c series f64 := a + b
				return c[2]
			}`, 33.0),
			Entry("series-series mul f64", `{
				a series f64 := [2.0, 3.0]
				b series f64 := [4.0, 5.0]
				c series f64 := a * b
				return c[1]
			}`, 15.0),

			// Series slicing
			Entry("series slice", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t series f64 := s[1:4]
				return t[0]
			}`, 2.0),
			Entry("series slice with an open end", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t := s[3:]
				return t[1]
			}`, 5.0),
			Entry("series slice with an open start", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t := s[:2]
				return f64(len(t)) + t[1]
			}`, 4.0),
			Entry("series slice with no bounds", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t := s[:]
				return f64(len(t)) + t[4]
			}`, 10.0),
			Entry("series slice with a negative end", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t := s[0:-1]
				return f64(len(t)) + t[3]
			}`, 8.0),
			Entry("series slice with a negative start", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t := s[-2:]
				return f64(len(t)) + t[0]
			}`, 6.0),
			Entry("series slice with a negative start and end", `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				t := s[-3:-1]
				return f64(len(t)) + t[0]
			}`, 5.0),
			Entry("series slice keeps the parent on a write to the slice", `{
				s := [1.0, 2.0, 3.0, 4.0]
				t := s[1:3]
				t[0] = 9.0
				return t[0] * 10.0 + s[1]
			}`, 92.0),
			Entry("series slice keeps its data on a write to the parent", `{
				s := [1.0, 2.0, 3.0, 4.0]
				t := s[1:3]
				s[2] = 7.0
				return t[1]
			}`, 3.0),

			// Series negation
			Entry("series negate f64", `{
				s series f64 := [10.0, 20.0, 30.0]
				t series f64 := -s
				return t[0]
			}`, -10.0),
			Entry("series double negate f64", `{
				s series f64 := [-10.0, -20.0, -30.0]
				t series f64 := --s
				return t[1]
			}`, -20.0),

			// Series comparison
			Entry("series-series comparison", `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [2.0, 2.0, 2.0]
				t := a > b
				return t[1]
			}`, true),

			// Integer series operations (i32)
			Entry("integer series add i32", `{
				s series i32 := [10, 20, 30]
				t series i32 := s + 5
				return t[1]
			}`, int32(25)),
			Entry("integer series mod i32", `{
				s series i32 := [10, 21, 32]
				t series i32 := s % 5
				return t[1]
			}`, int32(1)),
			Entry("series-series mod i32", `{
				a series i32 := [10, 21, 32]
				b series i32 := [3, 4, 5]
				c series i32 := a % b
				return c[1]
			}`, int32(1)),

			// Scalar-series reverse operations (f64)
			Entry("scalar-series rsub f64", `{
				s series f64 := [10.0, 20.0, 30.0]
				t series f64 := 100.0 - s
				return t[0]
			}`, float64(90.0)),
			Entry("scalar-series rdiv f64", `{
				s series f64 := [2.0, 4.0, 5.0]
				t series f64 := 100.0 / s
				return t[0]
			}`, float64(50.0)),

			// Scalar-series reverse operations (i64)
			Entry("scalar-series rsub i64", `{
				s series i64 := [10, 20, 30]
				t series i64 := 100 - s
				return t[0]
			}`, int64(90)),
			Entry("scalar-series rdiv i64", `{
				s series i64 := [2, 4, 5]
				t series i64 := 100 / s
				return t[0]
			}`, int64(50)),

			// Scalar-series reverse operations (i32)
			Entry("scalar-series rsub i32", `{
				s series i32 := [10, 20, 30]
				t series i32 := 100 - s
				return t[0]
			}`, int32(90)),
			Entry("scalar-series rdiv i32", `{
				s series i32 := [2, 4, 5]
				t series i32 := 100 / s
				return t[0]
			}`, int32(50)),

			// Scalar-series reverse operations (i16)
			Entry("scalar-series rsub i16", `{
				s series i16 := [10, 20, 30]
				t series i16 := 100 - s
				return t[0]
			}`, int16(90)),
			Entry("scalar-series rdiv i16", `{
				s series i16 := [2, 4, 5]
				t series i16 := 100 / s
				return t[0]
			}`, int16(50)),

			// Scalar-series reverse operations (i8)
			Entry("scalar-series rsub i8", `{
				s series i8 := [10, 20, 30]
				t series i8 := 100 - s
				return t[0]
			}`, int8(90)),
			Entry("scalar-series rdiv i8", `{
				s series i8 := [2, 4, 5]
				t series i8 := 100 / s
				return t[0]
			}`, int8(50)),

			// Scalar-series reverse operations (u64)
			Entry("scalar-series rsub u64", `{
				s series u64 := [10, 20, 30]
				t series u64 := 100 - s
				return t[0]
			}`, uint64(90)),
			Entry("scalar-series rdiv u64", `{
				s series u64 := [2, 4, 5]
				t series u64 := 100 / s
				return t[0]
			}`, uint64(50)),

			// Scalar-series reverse operations (u32)
			Entry("scalar-series rsub u32", `{
				s series u32 := [10, 20, 30]
				t series u32 := 100 - s
				return t[0]
			}`, uint32(90)),
			Entry("scalar-series rdiv u32", `{
				s series u32 := [2, 4, 5]
				t series u32 := 100 / s
				return t[0]
			}`, uint32(50)),

			// Scalar-series reverse operations (u16)
			Entry("scalar-series rsub u16", `{
				s series u16 := [10, 20, 30]
				t series u16 := 100 - s
				return t[0]
			}`, uint16(90)),
			Entry("scalar-series rdiv u16", `{
				s series u16 := [2, 4, 5]
				t series u16 := 100 / s
				return t[0]
			}`, uint16(50)),

			// Scalar-series reverse operations (u8)
			Entry("scalar-series rsub u8", `{
				s series u8 := [10, 20, 30]
				t series u8 := 100 - s
				return t[0]
			}`, uint8(90)),
			Entry("scalar-series rdiv u8", `{
				s series u8 := [2, 4, 5]
				t series u8 := 100 / s
				return t[0]
			}`, uint8(50)),

			// Scalar-series reverse operations (f32)
			Entry("scalar-series rsub f32", `{
				s series f32 := [10.0, 20.0, 30.0]
				t series f32 := 100.0 - s
				return t[0]
			}`, float32(90.0)),
			Entry("scalar-series rdiv f32", `{
				s series f32 := [2.0, 4.0, 5.0]
				t series f32 := 100.0 / s
				return t[0]
			}`, float32(50.0)),

			// Series-scalar operations (various types)
			Entry("series-scalar add u8", `{
				s series u8 := [10, 20, 30]
				t series u8 := s + 5
				return t[0]
			}`, uint8(15)),
			Entry("series-scalar sub u16", `{
				s series u16 := [100, 200, 300]
				t series u16 := s - 10
				return t[0]
			}`, uint16(90)),
			Entry("series-scalar mul u32", `{
				s series u32 := [10, 20, 30]
				t series u32 := s * 3
				return t[0]
			}`, uint32(30)),
			Entry("series-scalar div u64", `{
				s series u64 := [100, 200, 300]
				t series u64 := s / 10
				return t[0]
			}`, uint64(10)),
			Entry("series-scalar mod i8", `{
				s series i8 := [17, 23, 31]
				t series i8 := s % 5
				return t[0]
			}`, int8(2)),
			Entry("series-scalar add i16", `{
				s series i16 := [10, 20, 30]
				t series i16 := s + 5
				return t[0]
			}`, int16(15)),
			Entry("series-scalar sub i32", `{
				s series i32 := [100, 200, 300]
				t series i32 := s - 10
				return t[0]
			}`, int32(90)),
			Entry("series-scalar mul i64", `{
				s series i64 := [10, 20, 30]
				t series i64 := s * 3
				return t[0]
			}`, int64(30)),
			Entry("series-scalar div f32", `{
				s series f32 := [100.0, 200.0, 300.0]
				t series f32 := s / 10.0
				return t[0]
			}`, float32(10.0)),
			Entry("series-scalar add f64 (explicit)", `{
				s series f64 := [10.0, 20.0, 30.0]
				t series f64 := s + 5.0
				return t[0]
			}`, float64(15.0)),

			// Element-wise logical operators on bool series
			Entry("series and series (true element)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				c series f64 := [0.0, 0.0]
				r := (a > b) and (a > c)
				return r[0]
			}`, true),
			Entry("series and series (false element)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				c series f64 := [0.0, 0.0]
				r := (a > b) and (a > c)
				return r[1]
			}`, false),
			Entry("series or series (true element)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				c series f64 := [9.0, 9.0]
				r := (a > b) or (a > c)
				return r[0]
			}`, true),
			Entry("series or series (false element)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				c series f64 := [9.0, 9.0]
				r := (a > b) or (a > c)
				return r[1]
			}`, false),
			Entry("not series", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := not (a > b)
				return r[1]
			}`, true),
			Entry("series and scalar true (identity)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := (a > b) and true
				return r[0]
			}`, true),
			Entry("series and scalar false (zeroes)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := (a > b) and false
				return r[0]
			}`, false),
			Entry("series or scalar true (fills)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := (a > b) or true
				return r[1]
			}`, true),
			Entry("series or scalar false (identity)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := (a > b) or false
				return r[1]
			}`, false),
			Entry("scalar true and series (identity)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := true and a > b
				return r[0]
			}`, true),
			Entry("scalar false or series (identity)", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := false or a > b
				return r[0]
			}`, true),
			Entry("scalar or series between scalars", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := false or a > b or false
				return f64(len(r)) + f64(u8(r[1]))
			}`, 2.0),
			Entry("scalars and series", `{
				a series f64 := [5.0, 1.0]
				b series f64 := [3.0, 3.0]
				r := true and true and a > b
				return f64(len(r)) + f64(u8(r[0]))
			}`, 3.0),
			Entry("negate series", `{
				x series f64 := [1.0, 2.0, 3.0]
				r := -x
				return r[1]
			}`, float64(-2.0)),
		)

		It("Should give the length of a series literal", func(ctx SpecContext) {
			expectBody(ctx, `{
				return len([1, 2, 3])
			}`, int64(3))
		})

		DescribeTable("index wider than an i32",
			expectBody,
			Entry("len index", `{
				s series f64 := [1.0, 2.0, 3.0]
				return s[len(s) - 1]
			}`, 3.0),
			Entry("range index", `{
				s series f64 := [1.0, 2.0, 3.0]
				acc := 0.0
				for i := range(len(s)) {
					acc = acc + s[i]
				}
				return acc
			}`, 6.0),
			Entry("u64 index", `{
				s series f64 := [1.0, 2.0, 3.0]
				i u64 := 1
				return s[i]
			}`, 2.0),
			Entry("u32 index", `{
				s series f64 := [1.0, 2.0, 3.0]
				i u32 := 2
				return s[i]
			}`, 3.0),
			Entry("literal-first index", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := 1
				return s[1 + i]
			}`, 3.0),
			Entry("indexed assignment", `{
				s series f64 := [1.0, 2.0, 3.0]
				s[len(s) - 1] = 9.0
				return s[2]
			}`, 9.0),
			Entry("indexed compound assignment", `{
				s series f64 := [1.0, 2.0, 3.0]
				s[len(s) - 1] += 9.0
				return s[2]
			}`, 12.0),
			Entry("slice start", `{
				s series f64 := [1.0, 2.0, 3.0]
				t series f64 := s[len(s) - 2:]
				return t[0]
			}`, 2.0),
			Entry("slice end", `{
				s series f64 := [1.0, 2.0, 3.0]
				t series f64 := s[1:len(s)]
				return t[1]
			}`, 3.0),
		)

		DescribeTable("64-bit index outside the series traps",
			func(ctx SpecContext, index string) {
				source := fmt.Sprintf(`func test() f64 {
					s series f64 := [1.0, 2.0, 3.0]
					i i64 := %s
					return s[i]
				}`, index)
				output := MustSucceed(compileWithHostImports(ctx, source, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				test := mod.ExportedFunction("test")
				Expect(test).ToNot(BeNil())
				Expect(test.Call(ctx)).Error().To(MatchError(ContainSubstring(
					"index " + index + " out of bounds for series of size 3",
				)))
			},
			Entry("past the end", "3"),
			Entry("before the start", "-4"),
		)

		It("should count a negative 64-bit index from the end", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `func test() f64 {
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := -3
				return s[i]
			}`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			results := MustSucceed(mod.ExportedFunction("test").Call(ctx))
			assertResult(results[0], 1.0)
		})

		DescribeTable(
			"should keep an indexed write to a stateful series from the first call",
			func(ctx SpecContext, write string) {
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
				func test() i64 {
					s series i64 $= [0, 0]
					%s
					return s[0]
				}`, write), nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				test := mod.ExportedFunction("test")
				for _, expected := range []uint64{1, 2, 3} {
					Expect(test.Call(ctx)).To(ConsistOf(expected))
				}
			},
			Entry("assignment", "s[0] = s[0] + 1"),
			Entry("compound assignment", "s[0] += 1"),
		)

		Describe("Index function", func() {
			// The body of the function before and after its host call. The host
			// call sits inside the if block, so an index in range does not reach it.
			var (
				maxI32 = []byte{0x42, 0xff, 0xff, 0xff, 0xff, 0x07}
				minI32 = []byte{0x42, 0x80, 0x80, 0x80, 0x80, 0x78}
				get    = []byte{0x20, 0x00}
				report = bytes.Join([][]byte{{0x04, 0x40}, get, {0x10}}, nil)
				signed = bytes.Join([][]byte{
					get, maxI32, {0x55}, get, minI32, {0x53}, {0x72}, report,
				}, nil)
				unsigned = bytes.Join([][]byte{get, maxI32, {0x56}, report}, nil)
				tail     = []byte{0x1a, 0x0b, 0x20, 0x00, 0xa7}
			)
			source := func(indexType string) string {
				return fmt.Sprintf(`func test() f64 {
					s series f64 := [1.0, 2.0, 3.0]
					i %s := 1
					return s[i]
				}`, indexType)
			}

			DescribeTable("should check the range in WASM",
				func(ctx SpecContext, indexType string, head, absent []byte) {
					output := MustSucceed(
						compileWithHostImports(ctx, source(indexType), nil),
					)
					Expect(bytes.Contains(output.WASM, head)).To(BeTrue())
					Expect(bytes.Contains(output.WASM, tail)).To(BeTrue())
					Expect(bytes.Contains(output.WASM, absent)).To(BeFalse())
				},
				Entry("i64", "i64", signed, unsigned),
				Entry("u64", "u64", unsigned, signed),
				Entry("u32", "u32", signed, unsigned),
			)

			It("should not export the function", func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, source("i64"), nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				Expect(mod.ExportedFunction("$index_from_i64")).To(BeNil())
			})

			It("should leave the function out of a program with no 64-bit index",
				func(ctx SpecContext) {
					output := MustSucceed(
						compileWithHostImports(ctx, source("i32"), nil),
					)
					Expect(bytes.Contains(output.WASM, signed)).To(BeFalse())
					Expect(bytes.Contains(output.WASM, unsigned)).To(BeFalse())
				},
			)
		})

		DescribeTable("index that does not fit in an i32 traps",
			func(ctx SpecContext, body, index string) {
				source := "func test() f64 " + body
				output := MustSucceed(compileWithHostImports(ctx, source, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				test := mod.ExportedFunction("test")
				Expect(test).ToNot(BeNil())
				Expect(test.Call(ctx)).Error().To(MatchError(ContainSubstring(
					"index " + index + " out of bounds for an i32 series index",
				)))
			},
			Entry("i64 above the range", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := 4294967297
				return s[i]
			}`, "4294967297"),
			Entry("i64 below the range", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := -4294967297
				return s[i]
			}`, "-4294967297"),
			Entry("u64 of 2^31", `{
				s series f64 := [1.0, 2.0, 3.0]
				i u64 := 2147483648
				return s[i]
			}`, "2147483648"),
			Entry("u64 counter below zero", `{
				s series f64 := [1.0, 2.0, 3.0]
				i u64 := 0
				return s[i - 1]
			}`, "18446744073709551615"),
			Entry("u32 of 2^32 - 1", `{
				s series f64 := [1.0, 2.0, 3.0]
				i u32 := 4294967295
				return s[i]
			}`, "4294967295"),
			Entry("u32 counter below zero", `{
				s series f64 := [1.0, 2.0, 3.0]
				i u32 := 0
				return s[i - 1]
			}`, "4294967295"),
			Entry("indexed assignment", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := 4294967297
				s[i] = 9.0
				return s[0]
			}`, "4294967297"),
			Entry("indexed compound assignment", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := 4294967297
				s[i] += 9.0
				return s[0]
			}`, "4294967297"),
			Entry("slice start", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := 4294967297
				t series f64 := s[i:]
				return t[0]
			}`, "4294967297"),
			Entry("slice end", `{
				s series f64 := [1.0, 2.0, 3.0]
				i i64 := 4294967297
				t series f64 := s[0:i]
				return t[0]
			}`, "4294967297"),
		)
	})

	Describe("Unit Literals", func() {
		DescribeTable(
			"Should compile a unit literal as the number in the unit of its target",
			func(ctx SpecContext, result, literal string, expected float64) {
				output := MustSucceed(compile(ctx, `
				func get() `+result+` {
					return `+literal+`
				}
				`))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				results := MustSucceed(mod.ExportedFunction("get").Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(math.Float64frombits(results[0])).To(Equal(expected))
			},
			Entry("in the same unit", "f64 ms", "300ms", 300.0),
			Entry("in a smaller unit", "f64 ns", "300ms", 300e6),
			Entry("in a larger unit", "f64 km", "5000m", 5.0),
			Entry("a pressure", "f64 psi", "100psi", 100.0),
		)
	})

	Describe("Units of Generic Results", func() {
		DescribeTable(
			"Should convert the result of a generic function to the unit of its target",
			func(ctx SpecContext, body string) {
				output := MustSucceed(compile(ctx, `
				import math
				func g(x f64 ms) f64 ms { return x }
				func get() f64 ms {
					a f64 s := -2s
					`+body+`
				}
				`))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				results := MustSucceed(mod.ExportedFunction("get").Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(math.Float64frombits(results[0])).To(Equal(2000.0))
			},
			Entry("in a return", "return math.abs(a)"),
			Entry("in a declaration", "b f64 ms := math.abs(a)\nreturn b"),
			Entry("in an assignment", "b f64 ms := 0ms\nb = math.abs(a)\nreturn b"),
			Entry("in an argument", "return g(math.abs(a))"),
			Entry("in a sum", "return math.abs(a) + 0ms"),
		)
	})

	Describe("Unit Casts", func() {
		DescribeTable(
			"Should convert the unit before it narrows the type",
			func(ctx SpecContext, from, to, value string, expected int64) {
				output := MustSucceed(compile(ctx, fmt.Sprintf(`
				func conv() {x %s = %s} %s {
					return %s(x)
				}

				func main() i64 {
					return i64(conv())
				}
				`, from, value, to, to)))
				Expect(int64(callMain(ctx, r, output))).To(Equal(expected))
			},
			Entry("a 32-bit integer to an 8-bit integer",
				"i32 ms", "i8 s", "1500ms", int64(1)),
			Entry("a 32-bit integer to a 16-bit integer",
				"i32 ms", "i16 s", "100000ms", int64(100)),
			Entry("an unsigned integer to a signed integer",
				"u32 ms", "i32 s", "3000000000ms", int64(3000000)),
			Entry("a signed integer to a wider unsigned integer",
				"i16 ms", "u32 s", "-2000ms", int64(4294967294)),
			Entry("an 8-bit signed integer to a 16-bit unsigned integer",
				"i8 ms", "u16 s", "-100ms", int64(0)),
			Entry("a 32-bit signed integer to a 64-bit unsigned integer",
				"i32 ms", "u64 s", "-2000ms", int64(-2)),
			Entry("a 16-bit signed integer to a 16-bit unsigned integer",
				"i16 torr", "u16 Pa", "250torr", int64(33330)),
			Entry("a 32-bit signed integer to a 32-bit unsigned integer",
				"i32 torr", "u32 Pa", "20000000torr", int64(2666447368)),
		)
	})

	Describe("String Operations", func() {
		var strMod *stlstrings.Host
		var strState *stlstrings.ProgramState

		BeforeEach(func(ctx SpecContext) {
			strMod, strState, _ = bindDefaultModules(ctx, r)
		})

		It("Should return string handle from function", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func concat() str {
				a str := "hello"
				b str := " world"
				return a + b
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			concat := mod.ExportedFunction("concat")
			results := MustSucceed(concat.Call(ctx))
			Expect(results).To(HaveLen(1))
			handle := uint32(results[0])
			Expect(handle).To(BeNumerically(">", 0))
			str := MustBeOK(strState.Get(handle))
			Expect(str).To(Equal("hello world"))
		})

		It(
			"Should execute string concatenation with multiple operands",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func concat() bool {
				a str := "hello"
				b str := " "
				c str := "world"
				result str := a + b + c
				return result == "hello world"
			}
			`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				concat := mod.ExportedFunction("concat")
				results := MustSucceed(concat.Call(ctx))
				Expect(results).To(ConsistOf(uint64(1)))
			},
		)

		It("Should execute string equality - equal strings", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func equal() bool {
				a str := "hello"
				b str := "hello"
				return a == b
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			equal := mod.ExportedFunction("equal")
			results := MustSucceed(equal.Call(ctx))
			Expect(results).To(ConsistOf(uint64(1)))
		})

		It("Should execute string equality - different strings", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func notEqual() bool {
				a str := "hello"
				b str := "world"
				return a == b
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			notEqual := mod.ExportedFunction("notEqual")
			results := MustSucceed(notEqual.Call(ctx))
			Expect(results).To(ConsistOf(uint64(0)))
		})

		It("Should execute string inequality", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func notEqual() bool {
				a str := "hello"
				b str := "world"
				return a != b
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			notEqual := mod.ExportedFunction("notEqual")
			results := MustSucceed(notEqual.Call(ctx))
			Expect(results).To(ConsistOf(uint64(1)))
		})

		It(
			"Should verify concatenated string matches expected value",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func concatMatch() bool {
				a str := "hello"
				b str := " world"
				c str := a + b
				return c == "hello world"
			}
			`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				concatMatch := mod.ExportedFunction("concatMatch")
				results := MustSucceed(concatMatch.Call(ctx))
				Expect(results).To(ConsistOf(uint64(1)))
			},
		)

		It("Should execute string compound concatenation", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func build() bool {
				s str := "hello"
				s += " "
				s += "world"
				return s == "hello world"
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			build := mod.ExportedFunction("build")
			results := MustSucceed(build.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(1)))
		})

		It(
			"Should execute string compound concatenation with variable",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func build() bool {
				s str := "a"
				suffix str := "b"
				s += suffix
				return s == "ab"
			}
			`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				build := mod.ExportedFunction("build")
				results := MustSucceed(build.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(1)))
			},
		)

		DescribeTable("indexed compound assignments",
			expectBody,
			Entry("i32 indexed +=", `{
				arr series i32 := [1, 2, 3]
				arr[0] += 10
				return arr[0]
			}`, int32(11)),
			Entry("i64 indexed -=", `{
				arr series i64 := [100, 200, 300]
				arr[1] -= 50
				return arr[1]
			}`, int64(150)),
			Entry("f64 indexed *=", `{
				arr series f64 := [2.0, 3.0, 4.0]
				arr[2] *= 2.5
				return arr[2]
			}`, float64(10.0)),
			Entry("f32 indexed /=", `{
				arr series f32 := [10.0, 20.0]
				arr[0] /= 2.0
				return arr[0]
			}`, float32(5.0)),
			Entry("i64 indexed %=", `{
				arr series i64 := [17, 23]
				arr[0] %= 5
				return arr[0]
			}`, int64(2)),
			Entry("indexed compound with variable index", `{
				arr series i32 := [10, 20, 30]
				i i32 := 1
				arr[i] += 5
				return arr[1]
			}`, int32(25)),
			Entry("indexed compound with expression index", `{
				arr series i32 := [10, 20, 30]
				arr[1 + 1] += 7
				return arr[2]
			}`, int32(37)),
			Entry("indexed compound with variable value", `{
				arr series i32 := [10, 20, 30]
				delta i32 := 15
				arr[0] += delta
				return arr[0]
			}`, int32(25)),
			Entry("chained indexed compound assignments", `{
				arr series i32 := [100, 200, 300]
				arr[0] += 10
				arr[0] *= 2
				return arr[0]
			}`, int32(220)),
			Entry("multiple elements indexed compound", `{
				arr series i64 := [10, 20, 30]
				arr[0] += 1
				arr[1] += 2
				arr[2] += 3
				return arr[0] + arr[1] + arr[2]
			}`, int64(66)),
		)

		DescribeTable("whole-series compound assignments",
			expectBody,
			// series += scalar (broadcast)
			Entry("series += scalar f64", `{
				s series f64 := [1.0, 2.0, 3.0]
				s += 10.0
				return s[1]
			}`, float64(12.0)),
			Entry("series -= scalar i32", `{
				s series i32 := [10, 20, 30]
				s -= 5
				return s[0]
			}`, int32(5)),
			Entry("series *= scalar", `{
				s series f64 := [2.0, 3.0, 4.0]
				s *= 10.0
				return s[0]
			}`, float64(20.0)),
			Entry("series /= scalar", `{
				s series f64 := [100.0, 200.0]
				s /= 10.0
				return s[1]
			}`, float64(20.0)),
			Entry("series %= scalar", `{
				s series i64 := [17, 23]
				s %= 5
				return s[0]
			}`, int64(2)),

			// series += series (element-wise)
			Entry("series += series f64", `{
				a series f64 := [1.0, 2.0, 3.0]
				b series f64 := [10.0, 20.0, 30.0]
				a += b
				return a[1]
			}`, float64(22.0)),
			Entry("series -= series i32", `{
				a series i32 := [100, 200, 300]
				b series i32 := [10, 20, 30]
				a -= b
				return a[2]
			}`, int32(270)),
			Entry("series *= series", `{
				a series f64 := [2.0, 3.0]
				b series f64 := [4.0, 5.0]
				a *= b
				return a[1]
			}`, float64(15.0)),
			Entry("series /= series", `{
				a series f64 := [100.0, 200.0]
				b series f64 := [10.0, 20.0]
				a /= b
				return a[0]
			}`, float64(10.0)),

			// Chained operations
			Entry("chained series compound assignments", `{
				s series f64 := [10.0, 20.0]
				s += 5.0
				s *= 2.0
				return s[0]
			}`, float64(30.0)),

			// Multiple series modifications
			Entry("multiple series compound operations", `{
				a series i64 := [10, 20]
				b series i64 := [1, 2]
				a += b
				b += a
				return a[0] + b[0]
			}`, int64(23)), // a[0]=11, b[0]=12, sum=23
		)
	})

	Describe("Compound Assignment Operators", func() {
		DescribeTable("numeric compound assignments",
			expectBody,
			Entry("i64 plus equals", `{
				x i64 := 10
				x += 5
				return x
			}`, int64(15)),
			Entry("i64 minus equals", `{
				x i64 := 10
				x -= 3
				return x
			}`, int64(7)),
			Entry("i64 multiply equals", `{
				x i64 := 10
				x *= 4
				return x
			}`, int64(40)),
			Entry("i64 divide equals", `{
				x i64 := 20
				x /= 4
				return x
			}`, int64(5)),
			Entry("i64 modulo equals", `{
				x i64 := 17
				x %= 5
				return x
			}`, int64(2)),
			Entry("f64 plus equals", `{
				x f64 := 10.5
				x += 2.5
				return x
			}`, float64(13.0)),
			Entry("f64 minus equals", `{
				x f64 := 10.0
				x -= 3.5
				return x
			}`, float64(6.5)),
			Entry("f64 multiply equals", `{
				x f64 := 2.5
				x *= 4.0
				return x
			}`, float64(10.0)),
			Entry("f64 divide equals", `{
				x f64 := 15.0
				x /= 3.0
				return x
			}`, float64(5.0)),
			Entry("i32 plus equals", `{
				x i32 := 100
				x += 50
				return x
			}`, int32(150)),
			Entry("i32 multiply equals", `{
				x i32 := 7
				x *= 6
				return x
			}`, int32(42)),
			Entry("f32 plus equals", `{
				x f32 := 1.5
				x += 2.5
				return x
			}`, float32(4.0)),
			Entry("multiple compound assignments", `{
				x i64 := 10
				x += 5
				x *= 2
				x -= 10
				return x
			}`, int64(20)),
			Entry("compound assignment with expression", `{
				x i64 := 10
				y i64 := 3
				x += y * 2
				return x
			}`, int64(16)),
			Entry("compound assignment in conditional", `{
				x i64 := 10
				if x > 5 {
					x += 100
				}
				return x
			}`, int64(110)),
			Entry("compound assignment with parameter", `{
				x i64 := 5
				x *= x
				return x
			}`, int64(25)),
		)
	})

	Describe("Function Calls", func() {
		It("Should call a declared function named len", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func len(x i64) i64 {
				return x * 2
			}

			func main() i64 {
				return len(21)
			}
			`))
			Expect(callMain(ctx, r, output)).To(Equal(uint64(42)))
		})

		It("Should call another function and return its result", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func add() {a i64, b i64} i64 {
				return a + b
			}

			func main() i64 {
				return add(10, 32)
			}
			`))

			Expect(callMain(ctx, r, output)).To(Equal(uint64(42)))
		})

		It(
			"Should call functions with f64 arguments and return values",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func multiply() {x f64, y f64} f64 {
				return x * y
			}

			func main() f64 {
				return multiply(3.5, 2.0)
			}
			`))

				Expect(callMain(ctx, r, output)).To(Equal(math.Float64bits(7.0)))
			},
		)

		It("Should handle nested function calls", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func double() {x i64} i64 {
				return x * 2
			}

			func addOne() {x i64} i64 {
				return x + 1
			}

			func main() i64 {
				return double(addOne(10))
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			// double(addOne(10)) = double(11) = 22
			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(22)))
		})

		It("Should handle function calls in expressions", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func square() {x i64} i64 {
				return x * x
			}

			func main() i64 {
				a := square(3)
				b := square(4)
				return a + b
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			// 3^2 + 4^2 = 9 + 16 = 25
			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(25)))
		})

		It(
			"Should handle function calls as operands in binary expressions",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func getX() i64 {
				return 10
			}

			func getY() i64 {
				return 5
			}

			func main() i64 {
				return getX() + getY() * 2
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				// 10 + 5 * 2 = 10 + 10 = 20
				results := MustSucceed(main.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(20)))
			},
		)

		It("Should handle guarded recursive calls", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func factorial() {n i64} i64 {
				if n <= 1 {
					return 1
				}
				return n * factorial(n - 1)
			}

			func main() i64 {
				return factorial(5)
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			// 5! = 120
			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(120)))
		})

		It("Should handle forward function references", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func caller() i64 {
				return callee(42)
			}

			func callee() {x i64} i64 {
				return x * 2
			}

			func main() i64 {
				return caller()
			}
			`))

			Expect(callMain(ctx, r, output)).To(Equal(uint64(84)))
		})

		It("Should handle function calls with type coercion", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func processFloat() {x f64} f64 {
				return x * 2.0
			}

			func main() f64 {
				return processFloat(5)
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			// 5 coerced to 5.0, * 2.0 = 10.0
			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(math.Float64bits(10.0)))
		})

		It(
			"Should handle multiple function calls in a single expression",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func add() {a i64, b i64} i64 {
				return a + b
			}

			func main() i64 {
				return add(add(1, 2), add(3, 4))
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				// add(add(1, 2), add(3, 4)) = add(3, 7) = 10
				results := MustSucceed(main.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(10)))
			},
		)

		It("Should handle function calls with no arguments", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func getConstant() i64 {
				return 42
			}

			func main() i64 {
				return getConstant()
			}
			`))

			Expect(callMain(ctx, r, output)).To(Equal(uint64(42)))
		})

		It("Should handle function calls with many arguments", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func sum4() {a i64, b i64, c i64, d i64} i64 {
				return a + b + c + d
			}

			func main() i64 {
				return sum4(1, 2, 3, 4)
			}
			`))

			Expect(callMain(ctx, r, output)).To(Equal(uint64(10)))
		})

		It(
			"Should handle function calls in conditional expressions",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func isPositive() {x i64} bool {
				return x > 0
			}

			func abs() {x i64} i64 {
				if isPositive(x) {
					return x
				}
				return -x
			}

			func main() i64 {
				return abs(-42)
			}
			`))

				Expect(callMain(ctx, r, output)).To(Equal(uint64(42)))
			},
		)

		It(
			"Should use default value when optional argument omitted",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func add() {x i64, y i64 = 10} i64 {
				return x + y
			}

			func main() i64 {
				return add(5)
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				results := MustSucceed(main.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(15))) // 5 + 10 (default)
			},
		)

		DescribeTable(
			"Should use the default of a parameter in a unit of time",
			func(ctx SpecContext, param string, expected int64) {
				output := MustSucceed(compile(ctx, fmt.Sprintf(`
			func wait() {%s} i64 ms {
				return d
			}

			func main() i64 {
				return i64(wait())
			}
			`, param)))
				Expect(int64(callMain(ctx, r, output))).To(Equal(expected))
			},
			Entry("a duration in its own unit", "d i64 ms = 250ms", int64(250)),
			Entry("a duration in another unit", "d i64 ms = 2s", int64(2000)),
			Entry("a rate", "d i64 ms = 100Hz", int64(10)),
		)

		It(
			"Should override default when optional argument provided",
			func(ctx SpecContext) {
				output := MustSucceed(compile(ctx, `
			func add() {x i64, y i64 = 10} i64 {
				return x + y
			}

			func main() i64 {
				return add(5, 20)
			}
			`))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				results := MustSucceed(main.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(25))) // 5 + 20 (overridden)
			},
		)

		It("Should handle multiple optional parameters", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func sum() {a i64, b i64 = 100, c i64 = 200} i64 {
				return a + b + c
			}

			func main() i64 {
				x := sum(1)
				y := sum(1, 2)
				z := sum(1, 2, 3)
				return x + y + z
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			// x = 1 + 100 + 200 = 301
			// y = 1 + 2 + 200 = 203
			// z = 1 + 2 + 3 = 6
			// total = 510
			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(510)))
		})

		It("Should handle f64 default values", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func scale() {x f64, factor f64 = 2.5} f64 {
				return x * factor
			}

			func main() f64 {
				return scale(4.0)
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			// 4.0 * 2.5 = 10.0
			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(math.Float64bits(10.0)))
		})

		It("Should handle i32 default values", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func offset() {x i32, delta i32 = 5} i32 {
				return x + delta
			}

			func main() i32 {
				return offset(10)
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(15))) // 10 + 5
		})

		It("Should handle all optional parameters omitted", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func defaults() {a i64 = 1, b i64 = 2} i64 {
				return a + b
			}

			func main() i64 {
				return defaults()
			}
			`))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(3))) // 1 + 2
		})
	})

	Describe("String Functions", func() {
		var strMod *stlstrings.Host

		BeforeEach(func(ctx SpecContext) {
			strMod, _, _ = bindDefaultModules(ctx, r)
		})

		It("Should compare strings with default", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func isDefault() {s str = "default"} bool {
				return s == "default"
			}

			func main() bool {
				return isDefault()
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(1))) // true
		})

		It("Should compare overridden string parameter", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			func isHello() {s str = "default"} bool {
				return s == "hello"
			}

			func main() bool {
				return isHello("hello")
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			main := mod.ExportedFunction("main")
			Expect(main).ToNot(BeNil())

			results := MustSucceed(main.Call(ctx))
			Expect(results).To(HaveLen(1))
			Expect(results[0]).To(Equal(uint64(1))) // true
		})

		It(
			"Should return false when default string doesn't match",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func isHello() {s str = "world"} bool {
				return s == "hello"
			}

			func main() bool {
				return isHello()
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				main := mod.ExportedFunction("main")
				Expect(main).ToNot(BeNil())

				// Default is "world", comparing to "hello" should be false
				results := MustSucceed(main.Call(ctx))
				Expect(results).To(HaveLen(1))
				Expect(results[0]).To(Equal(uint64(0))) // false
			},
		)

		It(
			"Should keep long string literals intact after a named output write",
			func(ctx SpecContext) {
				long := strings.Repeat("a", 5000)
				output := MustSucceed(compileWithHostImports(ctx, fmt.Sprintf(`
			func split() {x i64} (lo i64, hi i64) {
				lo = x
				hi = x
			}

			func main() bool {
				s := "%s"
				return s == "%s"
			}
			`, long, long), nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				MustSucceed(mod.ExportedFunction("split").Call(ctx, 7))
				results := MustSucceed(mod.ExportedFunction("main").Call(ctx))
				Expect(results).To(Equal([]uint64{1}))
			},
		)
	})

	Describe("Unit Conversion Synthetic Functions", func() {
		BeforeEach(func(ctx SpecContext) { bindDefaultModules(ctx, r) })

		// analyzeScale returns a program in which a flow writes other to d and d to
		// each of sinks, and the index of its unit conversion function.
		analyzeScale := func(
			ctx SpecContext,
			declarations string,
			sinks ...symbol.Symbol,
		) (ir.IR, int) {
			GinkgoHelper()
			var writes strings.Builder
			writes.WriteString("other -> d\n")
			for _, sink := range sinks {
				writes.WriteString("d -> " + sink.Name + "\n")
			}
			prog := MustSucceed(text.Parse(text.Text{Raw: "sequence main() {\n" +
				declarations + "\nstage s1 {\n" + writes.String() +
				"}\n}\nstage {\nmain()\n}"}))
			inter, diag := text.Analyze(ctx, prog, NewRoot(nil, sinks...))
			// A conversion to a larger integer unit warns that it truncates.
			Expect(*diag).To(Or(
				BeEmpty(),
				HaveEach(HaveField("Code", codes.UnitPrecisionLoss.Code)),
			))
			for i, f := range inter.Functions {
				if strings.HasPrefix(f.Key, compiler.ScaleSyntheticPrefix) {
					return inter, i
				}
			}
			Fail("expected a unit conversion function")
			return inter, 0
		}
		// expectScaled compiles inter and expects its unit conversion function i to
		// return expected for input.
		expectScaled := func(
			ctx SpecContext,
			inter ir.IR,
			i int,
			input, expected any,
		) {
			GinkgoHelper()
			output := MustSucceed(compiler.Compile(ctx, inter))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			fn := mod.ExportedFunction(inter.Functions[i].Key)
			Expect(fn).ToNot(BeNil())
			arg := uint64(0)
			switch v := input.(type) {
			case int64:
				arg = uint64(v)
			case float64:
				arg = math.Float64bits(v)
			}
			results := MustSucceed(fn.Call(ctx, arg))
			Expect(results).To(HaveLen(1))
			assertResult(results[0], expected)
		}

		DescribeTable("Should convert its input to the unit of its output",
			func(ctx SpecContext, declarations string, input, expected any) {
				inter, i := analyzeScale(ctx, declarations)
				expectScaled(ctx, inter, i, input, expected)
			},
			Entry("to a larger unit",
				"d := 1min\nother := 120s", int64(120), int64(2)),
			Entry("to a larger unit with a remainder",
				"d := 1min\nother := 120s", int64(90), int64(1)),
			Entry("to a smaller unit",
				"d i64 ms := 1s\nother i64 min := 2min", int64(2), int64(120000)),
			Entry("a float",
				"d := 1.0bar\nother := 250.0kPa", float64(250), float64(2.5)),
			Entry("a rate to its period",
				"d := 1ns\nother := 10hz", int64(10), int64(100000000)),
			Entry("a rate to a period that rounds up",
				"d := 1ns\nother := 10hz", int64(60), int64(16666667)),
			Entry("a rate to a period that rounds down",
				"d := 1ns\nother := 10hz", int64(3), int64(333333333)),
			Entry("a rate in a larger unit",
				"d := 1us\nother := 1khz", int64(2), int64(500)),
			Entry("a negative rate",
				"d := 1ns\nother := 10hz", int64(-4), int64(-250000000)),
			Entry("a rate of zero to the maximum time span",
				"d := 1ns\nother := 10hz", int64(0), int64(math.MaxInt64)),
			Entry("a float rate",
				"d := 1.0s\nother := 1.0hz", float64(4), float64(0.25)),
		)

		DescribeTable("Should convert its input to the kind of its output",
			func(
				ctx SpecContext,
				declarations string,
				sink types.Type,
				input, expected any,
			) {
				inter, i := analyzeScale(ctx, declarations, symbol.Symbol{
					Name: "sink",
					Kind: symbol.KindChannel,
					Type: types.Chan(sink),
					ID:   100,
				})
				fn := inter.Functions[i]
				Expect(fn.Inputs[0].Type.Unwrap().Kind).ToNot(Equal(sink.Kind))
				Expect(fn.Outputs[0].Type.Kind).To(Equal(sink.Kind))
				expectScaled(ctx, inter, i, input, expected)
			},
			Entry("a 64-bit float to a 32-bit float",
				"d := 1.0bar\nother := 250.0kPa",
				types.F32(), float64(250), float32(2.5)),
			Entry("a 64-bit integer to a 32-bit integer",
				"d := 1min\nother := 120s", types.I32(), int64(120), int32(2)),
			Entry("a 64-bit integer to a 32-bit integer with a remainder",
				"d := 1min\nother := 90s", types.I32(), int64(90), int32(1)),
		)

		It("Should reject a conversion with more than one input", func(
			ctx SpecContext,
		) {
			inter, i := analyzeScale(ctx, "d := 1min\nother := 120s")
			fn := &inter.Functions[i]
			fn.Inputs = append(fn.Inputs, fn.Inputs[0])
			Expect(compiler.Compile(ctx, inter)).Error().To(MatchError(
				ContainSubstring("takes one input and one output"),
			))
		})

		It("Should reject a conversion between two dimensions", func(
			ctx SpecContext,
		) {
			inter, i := analyzeScale(ctx, "d := 1min\nother := 120s")
			inter.Functions[i].Outputs[0].Type.Unit = &types.Unit{
				Dimensions: types.DimPressure, Scale: 1, Name: "Pa",
			}
			Expect(compiler.Compile(ctx, inter)).Error().To(MatchError(
				ContainSubstring("cannot convert i64 s to i64 Pa"),
			))
		})
	})

	Describe("Format String Synthetic Functions", func() {
		var strMod *stlstrings.Host
		var strState *stlstrings.ProgramState
		var chanState *stlchannels.ProgramState

		BeforeEach(func(ctx SpecContext) {
			strMod, strState, chanState = bindDefaultModules(ctx, r)
		})

		DescribeTable("Should compile a flow-form format string",
			func(ctx SpecContext, format, expected string) {
				resolver := []symbol.Symbol{
					{
						Name: "trig",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   101,
					},
				}
				output := MustSucceed(compileWithHostImports(
					ctx,
					"trig -> "+format+" -> log",
					resolver,
				))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				synth := mod.ExportedFunction("expression_0")
				Expect(synth).ToNot(BeNil())
				results := MustSucceed(synth.Call(ctx))
				Expect(results).To(HaveLen(1))
				handle := uint32(results[0])
				Expect(handle).To(BeNumerically(">", 0))
				str := MustBeOK(strState.Get(handle))
				Expect(str).To(Equal(expected))
			},
			Entry("with a single literal placeholder", `f"v={42}"`, "v=42"),
			Entry("with a numeric format spec", `f"v={f64(3.14159):.2f}"`, "v=3.14"),
			Entry(
				"with multiple placeholders separated by literals",
				`f"a={1} b={i32(2):05d} c={f64(3.14):.2f}"`,
				"a=1 b=00002 c=3.14",
			),
			Entry("with only a placeholder", `f"{42}"`, "42"),
		)

		It("Numbers multiple synthetic functions independently", func(ctx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "trig",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   100,
				},
				{
					Name: "log_a",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   101,
				},
				{
					Name: "log_b",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   102,
				},
			}
			output := MustSucceed(compileWithHostImports(ctx, `
			trig -> `+`f"first={1}"`+` -> log_a
			trig -> `+`f"second={2}"`+` -> log_b
			`, resolver))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			Expect(mod.ExportedFunction("expression_0")).ToNot(BeNil())
			Expect(mod.ExportedFunction("expression_1")).ToNot(BeNil())
		})

		It(
			"Compiles a placeholder that reads a channel read/write variable",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "trig",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   101,
					},
					{
						Name: "log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   102,
					},
				}
				output := MustSucceed(compileWithHostImports(
					ctx,
					"cpu := sensor\ntrig -> "+`f"v={cpu}"`+" -> log",
					resolver,
				))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				chanState.Ingest(
					telem.UnaryFrame[uint32](100, telem.NewSeriesV[float32](3.5)),
				)
				synth := mod.ExportedFunction("expression_1")
				Expect(synth).ToNot(BeNil())
				handle := uint32(MustSucceed(synth.Call(ctx))[0])
				str := MustBeOK(strState.Get(handle))
				Expect(str).To(Equal("v=3.5"))
			},
		)
	})

	Describe("Numeric Type Execution", func() {
		DescribeTable("numeric type literals",
			expectBody,
			// i8 literals
			Entry("i8 literal", `{
				x i8 := 127
				return x
			}`, int8(127)),
			Entry("i8 negative", `{
				x i8 := -100
				return x
			}`, int8(-100)),
			Entry("i8 zero", `{
				x i8 := 0
				return x
			}`, int8(0)),

			// i16 literals
			Entry("i16 literal", `{
				x i16 := 32767
				return x
			}`, int16(32767)),
			Entry("i16 negative", `{
				x i16 := -10000
				return x
			}`, int16(-10000)),
			Entry("i16 zero", `{
				x i16 := 0
				return x
			}`, int16(0)),

			// i32 literals
			Entry("i32 literal", `{
				x i32 := 2147483647
				return x
			}`, int32(2147483647)),
			Entry("i32 negative", `{
				x i32 := -1000000
				return x
			}`, int32(-1000000)),

			// i64 literals
			Entry("i64 literal", `{
				x i64 := 9223372036854775807
				return x
			}`, int64(9223372036854775807)),
			Entry("i64 negative", `{
				x i64 := -1000000000000
				return x
			}`, int64(-1000000000000)),

			// u8 literals
			Entry("u8 literal", `{
				x u8 := 255
				return x
			}`, uint8(255)),
			Entry("u8 zero", `{
				x u8 := 0
				return x
			}`, uint8(0)),

			// u16 literals
			Entry("u16 literal", `{
				x u16 := 65535
				return x
			}`, uint16(65535)),
			Entry("u16 zero", `{
				x u16 := 0
				return x
			}`, uint16(0)),

			// u32 literals
			Entry("u32 literal", `{
				x u32 := 4294967295
				return x
			}`, uint32(4294967295)),
			Entry("u32 zero", `{
				x u32 := 0
				return x
			}`, uint32(0)),

			// u64 literals
			Entry("u64 literal", `{
				x u64 := 10000000000000
				return x
			}`, uint64(10000000000000)),
			Entry("u64 zero", `{
				x u64 := 0
				return x
			}`, uint64(0)),

			// f32 literals
			Entry("f32 literal", `{
				x f32 := 3.14
				return x
			}`, float32(3.14)),
			Entry("f32 negative", `{
				x f32 := -3.14
				return x
			}`, float32(-3.14)),
			Entry("f32 zero", `{
				x f32 := 0.0
				return x
			}`, float32(0.0)),

			// f64 literals
			Entry("f64 precision", `{
				x f64 := 3.141592653589793
				return x
			}`, 3.141592653589793),
			Entry("f64 negative", `{
				x f64 := -3.141592653589793
				return x
			}`, -3.141592653589793),
		)

		DescribeTable("typed arithmetic operations",
			expectBody,
			// i32 arithmetic
			Entry("i32 add", `{
				a i32 := 10
				b i32 := 20
				return a + b
			}`, int32(30)),
			Entry("i32 sub", `{
				a i32 := 30
				b i32 := 10
				return a - b
			}`, int32(20)),
			Entry("i32 mul", `{
				a i32 := 6
				b i32 := 7
				return a * b
			}`, int32(42)),
			Entry("i32 div", `{
				a i32 := 42
				b i32 := 6
				return a / b
			}`, int32(7)),
			Entry("i32 mod", `{
				a i32 := 17
				b i32 := 5
				return a % b
			}`, int32(2)),

			// i64 arithmetic
			Entry("i64 add", `{
				a i64 := 10
				b i64 := 20
				return a + b
			}`, int64(30)),
			Entry("i64 sub", `{
				a i64 := 30
				b i64 := 10
				return a - b
			}`, int64(20)),
			Entry("i64 mul", `{
				a i64 := 1000000
				b i64 := 1000000
				return a * b
			}`, int64(1000000000000)),
			Entry("i64 div", `{
				a i64 := 100
				b i64 := 4
				return a / b
			}`, int64(25)),
			Entry("i64 mod", `{
				a i64 := 17
				b i64 := 5
				return a % b
			}`, int64(2)),

			// f32 arithmetic
			Entry("f32 add", `{
				a f32 := 1.5
				b f32 := 2.5
				return a + b
			}`, float32(4.0)),
			Entry("f32 sub", `{
				a f32 := 5.5
				b f32 := 2.5
				return a - b
			}`, float32(3.0)),
			Entry("f32 mul", `{
				a f32 := 2.0
				b f32 := 3.0
				return a * b
			}`, float32(6.0)),
			Entry("f32 div", `{
				a f32 := 10.0
				b f32 := 4.0
				return a / b
			}`, float32(2.5)),

			// f64 arithmetic
			Entry("f64 add", `{
				a f64 := 1.5
				b f64 := 2.5
				return a + b
			}`, 4.0),
			Entry("f64 sub", `{
				a f64 := 5.5
				b f64 := 2.5
				return a - b
			}`, 3.0),
			Entry("f64 mul", `{
				a f64 := 2.0
				b f64 := 3.0
				return a * b
			}`, 6.0),
			Entry("f64 div", `{
				a f64 := 10.0
				b f64 := 4.0
				return a / b
			}`, 2.5),
		)

		DescribeTable("comparison operators",
			expectBody,
			// Less than
			Entry("i32 lt true", `{ return i32(5) < i32(10) }`, true),
			Entry("i32 lt false", `{ return i32(10) < i32(5) }`, false),
			Entry("i32 lt equal", `{ return i32(5) < i32(5) }`, false),
			Entry("f64 lt true", `{ return 1.5 < 2.5 }`, true),
			Entry("f64 lt false", `{ return 2.5 < 1.5 }`, false),

			// Less than or equal
			Entry("i32 le true", `{ return i32(5) <= i32(10) }`, true),
			Entry("i32 le equal", `{ return i32(5) <= i32(5) }`, true),
			Entry("i32 le false", `{ return i32(10) <= i32(5) }`, false),
			Entry("f64 le true", `{ return 1.5 <= 2.5 }`, true),

			// Greater than
			Entry("i32 gt true", `{ return i32(10) > i32(5) }`, true),
			Entry("i32 gt false", `{ return i32(5) > i32(10) }`, false),
			Entry("i32 gt equal", `{ return i32(5) > i32(5) }`, false),
			Entry("f64 gt true", `{ return 2.5 > 1.5 }`, true),

			// Greater than or equal
			Entry("i32 ge true", `{ return i32(10) >= i32(5) }`, true),
			Entry("i32 ge equal", `{ return i32(5) >= i32(5) }`, true),
			Entry("i32 ge false", `{ return i32(5) >= i32(10) }`, false),

			// Equality
			Entry("i32 eq true", `{ return i32(5) == i32(5) }`, true),
			Entry("i32 eq false", `{ return i32(5) == i32(6) }`, false),
			Entry("f64 eq true", `{ return 3.14 == 3.14 }`, true),
			Entry("f64 eq false", `{ return 3.14 == 3.15 }`, false),

			// Inequality
			Entry("i32 ne true", `{ return i32(5) != i32(6) }`, true),
			Entry("i32 ne false", `{ return i32(5) != i32(5) }`, false),
			Entry("f64 ne true", `{ return 3.14 != 3.15 }`, true),

			// Untyped integer literals
			Entry("literal eq", `{ return 3 == 5 }`, false),
			Entry("literal ne", `{ return 3 != 5 }`, true),
			Entry("literal lt", `{ return 3 < 5 }`, true),
			Entry("literal gt", `{ return 3 > 5 }`, false),
			Entry("literal le", `{ return 3 <= 5 }`, true),
			Entry("literal ge", `{ return 3 >= 5 }`, false),
		)

		DescribeTable(
			"logical operators",
			expectBody,
			// AND operations
			Entry(
				"and true true",
				`{ return i32(1) == i32(1) and i32(2) == i32(2) }`,
				true,
			),
			Entry(
				"and true false",
				`{ return i32(1) == i32(1) and i32(1) == i32(0) }`,
				false,
			),
			Entry(
				"and false true",
				`{ return i32(1) == i32(0) and i32(1) == i32(1) }`,
				false,
			),
			Entry(
				"and false false",
				`{ return i32(1) == i32(0) and i32(2) == i32(0) }`,
				false,
			),
			// OR operations
			Entry(
				"or true true",
				`{ return i32(1) == i32(1) or i32(2) == i32(2) }`,
				true,
			),
			Entry(
				"or true false",
				`{ return i32(1) == i32(1) or i32(1) == i32(0) }`,
				true,
			),
			Entry(
				"or false true",
				`{ return i32(1) == i32(0) or i32(1) == i32(1) }`,
				true,
			),
			Entry(
				"or false false",
				`{ return i32(1) == i32(0) or i32(2) == i32(0) }`,
				false,
			),
			// Chained operations
			Entry(
				"chained and",
				`{ return i32(1) == i32(1) and i32(2) == i32(2) and i32(3) == i32(3) }`,
				true,
			),
			Entry(
				"chained and with false",
				`{ return i32(1) == i32(1) and i32(2) == i32(2) and i32(1) == i32(0) }`,
				false,
			),
			Entry(
				"chained or",
				`{ return i32(1) == i32(0) or i32(2) == i32(0) or i32(1) == i32(1) }`,
				true,
			),
			Entry(
				"chained or all false",
				`{ return i32(1) == i32(0) or i32(2) == i32(0) or i32(3) == i32(0) }`,
				false,
			),
			// Mixed and/or with comparisons
			Entry(
				"comparison and",
				`{ return i32(5) < i32(10) and i32(10) < i32(20) }`,
				true,
			),
			Entry(
				"comparison or",
				`{ return i32(5) > i32(10) or i32(10) < i32(20) }`,
				true,
			),
		)

		DescribeTable(
			"unary operators",
			expectBody,
			// Numeric negation
			Entry("negate i32", `{
				x i32 := 42
				return -x
			}`, int32(-42)),
			Entry("negate negative i32", `{
				x i32 := -42
				return -x
			}`, int32(42)),
			Entry("negate i64", `{
				x i64 := 42
				return -x
			}`, int64(-42)),
			Entry("negate f64", `{
				x f64 := 3.14
				return -x
			}`, -3.14),
			Entry("negate f32", `{
				x f32 := 2.5
				return -x
			}`, float32(-2.5)),
			Entry("double negate i32", `{
				x i32 := 42
				return --x
			}`, int32(42)),
			Entry("double negate f64", `{
				x f64 := 3.14
				return --x
			}`, 3.14),
			// Logical not (Arc uses 'not' keyword, using comparisons for true/false)
			Entry("not true", `{ return not (i32(1) == i32(1)) }`, false),
			Entry("not false", `{ return not (i32(1) == i32(0)) }`, true),
			Entry("double not true", `{ return not not (i32(1) == i32(1)) }`, true),
			Entry(
				"double not false",
				`{ return not not (i32(1) == i32(0)) }`,
				false,
			),
			Entry("not comparison", `{ return not (i32(5) < i32(3)) }`, true),
		)

		DescribeTable("control flow",
			expectBody,
			Entry("if true branch", `{
				if i32(1) == i32(1) { return i32(1) }
				return i32(0)
			}`, int32(1)),
			Entry("if false branch", `{
				if i32(1) == i32(0) { return i32(1) }
				return i32(0)
			}`, int32(0)),
			Entry("if-else true", `{
				if i32(1) == i32(1) { return i32(1) } else { return i32(2) }
			}`, int32(1)),
			Entry("if-else false", `{
				if i32(1) == i32(0) { return i32(1) } else { return i32(2) }
			}`, int32(2)),
			Entry("if comparison true", `{
				x i32 := 10
				if x > i32(5) { return i32(1) } else { return i32(0) }
			}`, int32(1)),
			Entry("if comparison false", `{
				x i32 := 3
				if x > i32(5) { return i32(1) } else { return i32(0) }
			}`, int32(0)),
			Entry("nested if outer true inner true", `{
				x i32 := 10
				if x > i32(5) {
					if x > i32(8) { return i32(2) } else { return i32(1) }
				}
				return i32(0)
			}`, int32(2)),
			Entry("nested if outer true inner false", `{
				x i32 := 6
				if x > i32(5) {
					if x > i32(8) { return i32(2) } else { return i32(1) }
				}
				return i32(0)
			}`, int32(1)),
			Entry("if and", `{
				if i32(1) == i32(1) and i32(2) == i32(2) { return i32(1) }
				return i32(0)
			}`, int32(1)),
			Entry("if or", `{
				if i32(1) == i32(0) or i32(1) == i32(1) { return i32(1) }
				return i32(0)
			}`, int32(1)),
		)

		DescribeTable("type casting",
			expectBody,
			Entry("i32 to f64", `{
				x i32 := 42
				return f64(x)
			}`, 42.0),
			Entry("i32 to f32", `{
				x i32 := 42
				return f32(x)
			}`, float32(42.0)),
			Entry("f64 to i32", `{
				x f64 := 3.7
				return i32(x)
			}`, int32(3)),
			Entry("f64 to i32 negative", `{
				x f64 := -3.7
				return i32(x)
			}`, int32(-3)),
			Entry("i64 to i32", `{
				x i64 := 42
				return i32(x)
			}`, int32(42)),
			Entry("i32 to i64", `{
				x i32 := 42
				return i64(x)
			}`, int64(42)),
			Entry("u32 to i32", `{
				x u32 := 42
				return i32(x)
			}`, int32(42)),
			Entry("i32 to u32", `{
				x i32 := 42
				return u32(x)
			}`, uint32(42)),
			Entry("f32 to f64", `{
				x f32 := 3.14
				return f64(x)
			}`, float64(float32(3.14))),
			Entry("f64 to f32", `{
				x f64 := 3.14
				return f32(x)
			}`, float32(3.14)),
		)

		DescribeTable("variable scoping",
			expectBody,
			Entry("outer scope access", `{
				x i32 := 10
				if i32(1) == i32(1) { return x }
				return i32(0)
			}`, int32(10)),
			Entry("inner scope modification", `{
				x i32 := 10
				if i32(1) == i32(1) { x = i32(20) }
				return x
			}`, int32(20)),
			Entry("inner block return", `{
				x i32 := 10
				if i32(1) == i32(1) {
					y i32 := 20
					return y
				}
				return x
			}`, int32(20)),
			Entry("multiple nested scopes", `{
				a i32 := 1
				if i32(1) == i32(1) {
					b i32 := 2
					if i32(1) == i32(1) {
						c i32 := 3
						return a + b + c
					}
				}
				return i32(0)
			}`, int32(6)),
		)
	})

	Describe("Mixed numeric type channel arithmetic", func() {
		It(
			"Should compile torque-like expression with i64 and f32 channels",
			func(ctx SpecContext) {
				bindMockChannelModule(ctx, r, map[string]any{
					"read_i64": func(_ context.Context, channelID uint32) int64 { return 500 },
					"read_f32": func(_ context.Context, channelID uint32) float32 { return float32(1000.0) },
				})
				resolver := []symbol.Symbol{
					{
						Name: "input_power",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   1,
					},
					{
						Name: "drive_speed_fb",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   2,
					},
				}
				output := MustSucceed(compileWithHostImports(ctx, `
			func calculation() f32 {
				return f32(input_power*60)/(2*(3.14159)*(drive_speed_fb))
			}
			`, resolver))
				MustSucceed(r.Instantiate(ctx, output.WASM))
			},
		)

		It(
			"Should compile torque-like expression with f64 cast and f64 return",
			func(ctx SpecContext) {
				bindMockChannelModule(ctx, r, map[string]any{
					"read_i64": func(_ context.Context, channelID uint32) int64 { return 500 },
					"read_f64": func(_ context.Context, channelID uint32) float64 { return 1000.0 },
				})
				resolver := []symbol.Symbol{
					{
						Name: "input_power",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   1,
					},
					{
						Name: "drive_speed_fb",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   2,
					},
				}
				output := MustSucceed(compileWithHostImports(ctx, `
			func calculation() f64 {
				return f64(input_power*60)/(2*(3.14159)*(drive_speed_fb))
			}
			`, resolver))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				calculation := mod.ExportedFunction("calculation")
				Expect(calculation).ToNot(BeNil())
				results := MustSucceed(calculation.Call(ctx))
				Expect(results).To(HaveLen(1))
				result := math.Float64frombits(results[0])
				Expect(result).To(BeNumerically("~", 4.7746, 0.001))
			},
		)
	})

	Describe("Exact user reproduction from data dump", func() {
		for _, inputType := range []struct {
			name string
			t    types.Type
		}{
			{"i64", types.I64()},
			{"f32", types.F32()},
			{"f64", types.F64()},
		} {
			It(
				fmt.Sprintf(
					"Torque with input_power_calc_test=%s drive_speed_fb=f32",
					inputType.name,
				),
				func(ctx SpecContext) {
					bindMockChannelModule(ctx, r, map[string]any{
						"read_f32": func(_ context.Context, id uint32) float32 { return float32(1000.0) },
						"read_f64": func(_ context.Context, id uint32) float64 { return 500.0 },
						"read_i64": func(_ context.Context, id uint32) int64 { return 500 },
					})
					resolver := []symbol.Symbol{{
						Name: "input_power_calc_test",
						Kind: symbol.KindChannel,
						Type: types.Chan(inputType.t),
						ID:   1,
					}, {
						Name: "drive_speed_fb",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   2,
					}}
					output := MustSucceed(compileWithHostImports(ctx, `
				func calculation() f64 {
					return f64(input_power_calc_test*60)/(2*(3.14159)*f64(drive_speed_fb))
				}
				`, resolver))
					MustSucceed(r.Instantiate(ctx, output.WASM))
				},
			)
		}
	})

	Describe("Time Formatting", func() {
		var strMod *stlstrings.Host
		var strState *stlstrings.ProgramState
		BeforeEach(func(ctx SpecContext) {
			strMod, strState, _ = bindDefaultModules(ctx, r)
		})
		strOf := func(results []uint64) string {
			GinkgoHelper()
			Expect(results).To(HaveLen(1))
			return MustBeOK(strState.Get(uint32(results[0])))
		}

		It("Should format the cycle timestamp into a str local", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			import time
			func compute() str {
				t_str := time.format(time.now())
				return t_str
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			results := MustSucceed(mod.ExportedFunction("compute").Call(ctx))
			Expect(strOf(results)).To(Equal("1970-01-01T00:29:10Z"))
		})

		It("Should format inside a format string", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			import time
			func compute() str {
				return f"now {time.format(time.now())}"
			}
			`, nil))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			strMod.SetMemory(mod.Memory())
			results := MustSucceed(mod.ExportedFunction("compute").Call(ctx))
			Expect(strOf(results)).To(Equal("now 1970-01-01T00:29:10Z"))
		})

		Describe("Formats", func() {
			// Tuesday, January 17, 2012 at 08:32:05.25 UTC, in ISO week 3.
			stamp := time.Date(2012, time.January, 17, 8, 32, 5, 250_000_000, time.UTC).
				UnixNano()
			formatWith := func(ctx SpecContext, ns int64, format string) string {
				GinkgoHelper()
				output := MustSucceed(compileWithHostImports(ctx, `
				import time
				func compute(t i64 ns) str {
					return time.format(t, "`+format+`")
				}
				`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				results := MustSucceed(
					mod.ExportedFunction("compute").Call(ctx, uint64(ns)),
				)
				return strOf(results)
			}

			It("Should accept a literal format", func(ctx SpecContext) {
				Expect(formatWith(ctx, stamp, "%Y-%m-%d %H:%M:%S.%f")).
					To(Equal("2012-01-17 08:32:05.250000"))
			})

			It("Should accept a literal time zone", func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
				import time
				func compute(t i64 ns) str {
					return time.format(t, "%H:%M %Z", "America/Denver")
				}
				`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				results := MustSucceed(
					mod.ExportedFunction("compute").Call(ctx, uint64(stamp)),
				)
				Expect(strOf(results)).To(Equal("01:32 MST"))
			})

			It("Should accept a dynamic time zone", func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
				import time
				func compute(t i64 ns, fmt str, tz str) str {
					return time.format(t, fmt, tz)
				}
				`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				results := MustSucceed(mod.ExportedFunction("compute").Call(
					ctx,
					uint64(stamp),
					uint64(strState.Create("%H:%M %Z")),
					uint64(strState.Create("America/Denver")),
				))
				Expect(strOf(results)).To(Equal("01:32 MST"))
			})

			It("Should format into an f-string through a local", func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
				import time
				func compute(t i64 ns) str {
					clock := time.format(t, "%H:%M")
					return f"at {clock}"
				}
				`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				strMod.SetMemory(mod.Memory())
				results := MustSucceed(
					mod.ExportedFunction("compute").Call(ctx, uint64(stamp)),
				)
				Expect(strOf(results)).To(Equal("at 08:32"))
			})

			It("Should copy an unknown dynamic code through", func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
				import time
				func compute(t i64 ns, fmt str) str {
					return time.format(t, fmt)
				}
				`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				format := strState.Create("%Q %")
				results := MustSucceed(
					mod.ExportedFunction("compute").
						Call(ctx, uint64(stamp), uint64(format)),
				)
				Expect(strOf(results)).To(Equal("%Q %"))
			})
		})
	})

	Describe("Qualified Module Calls", func() {
		BeforeEach(func(ctx SpecContext) {
			bindDefaultModules(ctx, r)
		})

		It("Should execute time.now() via qualified name", func(ctx SpecContext) {
			output := MustSucceed(compileWithHostImports(ctx, `
			import time
			func compute() i64 ns {
				return time.now()
			}
			`, nil))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			compute := mod.ExportedFunction("compute")
			Expect(compute).ToNot(BeNil())

			results := MustSucceed(compute.Call(ctx))
			Expect(telem.TimeStamp(results[0])).To(Equal(cycleNow))
		})

		It(
			"Should resolve type variables consistently across arguments",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func square() {val f32} f32 {
				return val ^ 2
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				square := mod.ExportedFunction("square")
				Expect(square).ToNot(BeNil())

				results := MustSucceed(square.Call(ctx, uint64(math.Float32bits(3.0))))
				Expect(
					math.Float32frombits(uint32(results[0])),
				).To(BeNumerically("~", 9.0, 0.001))
			},
		)

		It(
			"Should execute ^ operator with literal integer arguments",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func compute() i64 {
				return 2 ^ 3
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				compute := mod.ExportedFunction("compute")
				Expect(compute).ToNot(BeNil())

				results := MustSucceed(compute.Call(ctx))
				Expect(results[0]).To(Equal(uint64(8)))
			},
		)

		It(
			"Should resolve output type variable from input types",
			func(ctx SpecContext) {
				output := MustSucceed(compileWithHostImports(ctx, `
			func compute() f64 {
				return 2.5 ^ 2.0
			}
			`, nil))

				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				compute := mod.ExportedFunction("compute")
				Expect(compute).ToNot(BeNil())

				results := MustSucceed(compute.Call(ctx))
				Expect(
					math.Float64frombits(results[0]),
				).To(BeNumerically("~", 6.25, 0.001))
			},
		)

		Describe("Signed division", func() {
			var (
				i32     = func(v int32) uint64 { return uint64(uint32(v)) }
				i64     = func(v int64) uint64 { return uint64(v) }
				compute = func(ctx SpecContext, dt string) api.Function {
					GinkgoHelper()
					output := MustSucceed(compileWithHostImports(ctx, `
					func compute(a `+dt+`, b `+dt+`) `+dt+` {
						return a / b
					}`, nil))
					mod := MustSucceed(r.Instantiate(ctx, output.WASM))
					return mod.ExportedFunction("compute")
				}
			)

			DescribeTable(
				"Should truncate toward zero and wrap",
				func(ctx SpecContext, dt string, a, b, expected uint64) {
					Expect(
						MustSucceed(compute(ctx, dt).Call(ctx, a, b)),
					).To(Equal([]uint64{expected}))
				},
				Entry("i8 minimum by -1", "i8",
					i32(math.MinInt8), i32(-1), i32(math.MinInt8)),
				Entry("i16 minimum by -1", "i16",
					i32(math.MinInt16), i32(-1), i32(math.MinInt16)),
				Entry("i32 minimum by -1", "i32",
					i32(math.MinInt32), i32(-1), i32(math.MinInt32)),
				Entry("i64 minimum by -1", "i64",
					i64(math.MinInt64), i64(-1), i64(math.MinInt64)),
				Entry("i32 by -1", "i32", i32(7), i32(-1), i32(-7)),
				Entry("i64 by -1", "i64", i64(7), i64(-1), i64(-7)),
				Entry("i32 negative", "i32", i32(-7), i32(2), i32(-3)),
				Entry("i64 negative", "i64", i64(-7), i64(2), i64(-3)),
			)

			literalDivisor := func(ctx SpecContext, dt, divisor string) api.Function {
				GinkgoHelper()
				output := MustSucceed(compileWithHostImports(ctx, `
				func compute(a `+dt+`) `+dt+` {
					b `+dt+` := -1
					return a / `+divisor+`
				}`, nil))
				mod := MustSucceed(r.Instantiate(ctx, output.WASM))
				return mod.ExportedFunction("compute")
			}

			DescribeTable(
				"Should give the same result for a divisor in the text",
				func(ctx SpecContext, dt, divisor string, a, expected uint64) {
					Expect(
						MustSucceed(literalDivisor(ctx, dt, divisor).Call(ctx, a)),
					).To(Equal([]uint64{expected}))
				},
				Entry("i32 by 2", "i32", "2",
					i32(-7), i32(-3)),
				Entry("i32 by -2", "i32", "-2",
					i32(-7), i32(3)),
				Entry("i32 a minimum by 2", "i32", "2",
					i32(math.MinInt32), i32(math.MinInt32/2)),
				Entry("i32 by -1", "i32", "-1",
					i32(7), i32(-7)),
				Entry("i32 a minimum by -1", "i32", "-1",
					i32(math.MinInt32), i32(math.MinInt32)),
				Entry("i32 a minimum by -1 in a variable", "i32", "b",
					i32(math.MinInt32), i32(math.MinInt32)),
				Entry("i32 a minimum by an expression", "i32", "(b * 1)",
					i32(math.MinInt32), i32(math.MinInt32)),
				Entry("i64 by 2", "i64", "2",
					i64(-7), i64(-3)),
				Entry("i64 by -2", "i64", "-2",
					i64(-7), i64(3)),
				Entry("i64 a minimum by 2", "i64", "2",
					i64(math.MinInt64), i64(math.MinInt64/2)),
				Entry("i64 by -1", "i64", "-1",
					i64(7), i64(-7)),
				Entry("i64 a minimum by -1", "i64", "-1",
					i64(math.MinInt64), i64(math.MinInt64)),
				Entry("i64 a minimum by -1 in a variable", "i64", "b",
					i64(math.MinInt64), i64(math.MinInt64)),
				Entry("i64 a minimum by an expression", "i64", "(b * 1)",
					i64(math.MinInt64), i64(math.MinInt64)),
			)

			DescribeTable(
				"Should trap on a literal zero divisor",
				func(ctx SpecContext, dt string) {
					Expect(literalDivisor(ctx, dt, "0").Call(ctx, 1)).Error().
						To(MatchError(ContainSubstring("integer divide by zero")))
				},
				Entry("i32", "i32"),
				Entry("i64", "i64"),
			)

			DescribeTable(
				"Should wrap in a compound assignment",
				func(ctx SpecContext, body string) {
					output := MustSucceed(compileWithHostImports(ctx, `
					func compute(a i32, b i32) i32 {`+body+`}`, nil))
					mod := MustSucceed(r.Instantiate(ctx, output.WASM))
					Expect(MustSucceed(mod.ExportedFunction("compute").Call(
						ctx, i32(math.MinInt32), i32(-1),
					))).To(Equal([]uint64{i32(math.MinInt32)}))
				},
				Entry("to a variable", `
						c := a
						c /= b
						return c
					`),
				Entry("to an element of a series", `
						c := [a, a]
						c[1] /= b
						return c[1]
					`),
			)

			DescribeTable(
				"Should trap on a zero divisor",
				func(ctx SpecContext, dt string) {
					Expect(compute(ctx, dt).Call(ctx, 1, 0)).Error().
						To(MatchError(ContainSubstring("integer divide by zero")))
				},
				Entry("i32", "i32"),
				Entry("i64", "i64"),
			)
		})

		Describe("math.abs", func() {
			var (
				i32    = func(v int32) uint64 { return uint64(uint32(v)) }
				i64    = func(v int64) uint64 { return uint64(v) }
				f32    = func(v float32) uint64 { return uint64(math.Float32bits(v)) }
				absI32 = []byte{
					0x41,
					0x00,
					0x20,
					0x00,
					0x6b,
					0x20,
					0x00,
					0x20,
					0x00,
					0x41,
					0x00,
					0x48,
					0x1b,
				}
				compile = func(ctx SpecContext, dt string) compiler.Output {
					GinkgoHelper()
					return MustSucceed(compileWithHostImports(ctx, `
					import math
					func compute(v `+dt+`) `+dt+` {
						return math.abs(v)
					}`, nil))
				}
			)

			DescribeTable(
				"Should give the absolute value in the type of the argument",
				func(ctx SpecContext, dt string, arg, expected uint64) {
					mod := MustSucceed(r.Instantiate(ctx, compile(ctx, dt).WASM))
					compute := mod.ExportedFunction("compute")
					Expect(
						MustSucceed(compute.Call(ctx, arg)),
					).To(Equal([]uint64{expected}))
				},
				Entry("i8 negative", "i8", i32(-5), i32(5)),
				Entry("i8 positive", "i8", i32(5), i32(5)),
				Entry("i8 minimum", "i8", i32(math.MinInt8), i32(math.MinInt8)),
				Entry("i16 negative", "i16", i32(-5), i32(5)),
				Entry("i16 minimum", "i16", i32(math.MinInt16), i32(math.MinInt16)),
				Entry("i32 negative", "i32", i32(-5), i32(5)),
				Entry("i32 minimum", "i32", i32(math.MinInt32), i32(math.MinInt32)),
				Entry("i64 negative", "i64", i64(-5), i64(5)),
				Entry("i64 minimum", "i64", i64(math.MinInt64), i64(math.MinInt64)),
				Entry("u8 maximum", "u8", uint64(math.MaxUint8), uint64(math.MaxUint8)),
				Entry(
					"u16 maximum",
					"u16",
					uint64(math.MaxUint16),
					uint64(math.MaxUint16),
				),
				Entry(
					"u32 maximum",
					"u32",
					uint64(math.MaxUint32),
					uint64(math.MaxUint32),
				),
				Entry(
					"u64 maximum",
					"u64",
					uint64(math.MaxUint64),
					uint64(math.MaxUint64),
				),
				Entry("f32 negative", "f32", f32(-1.5), f32(1.5)),
				Entry(
					"f64 negative",
					"f64",
					math.Float64bits(-1.5),
					math.Float64bits(1.5),
				),
				Entry("f64 negative infinity", "f64",
					math.Float64bits(math.Inf(-1)), math.Float64bits(math.Inf(1))),
				Entry("f64 negative zero", "f64",
					math.Float64bits(math.Copysign(0, -1)), math.Float64bits(0)),
			)

			It("Should give NaN for NaN", func(ctx SpecContext) {
				mod := MustSucceed(r.Instantiate(ctx, compile(ctx, "f64").WASM))
				compute := mod.ExportedFunction("compute")
				results := MustSucceed(compute.Call(ctx, math.Float64bits(math.NaN())))
				Expect(math.IsNaN(math.Float64frombits(results[0]))).To(BeTrue())
			})

			It("Should import no host function", func(ctx SpecContext) {
				mod := MustSucceed(r.CompileModule(ctx, compile(ctx, "i32").WASM))
				Expect(mod.ImportedFunctions()).To(BeEmpty())
			})

			It("Should not export the helper function", func(ctx SpecContext) {
				mod := MustSucceed(r.Instantiate(ctx, compile(ctx, "i32").WASM))
				Expect(mod.ExportedFunction("$abs_i32")).To(BeNil())
			})

			It("Should add the helper function only for a signed integer",
				func(ctx SpecContext) {
					Expect(
						bytes.Contains(compile(ctx, "i32").WASM, absI32),
					).To(BeTrue())
					Expect(
						bytes.Contains(compile(ctx, "u32").WASM, absI32),
					).To(BeFalse())
					Expect(
						bytes.Contains(compile(ctx, "f64").WASM, absI32),
					).To(BeFalse())
				},
			)

			It("Should reject a series", func(ctx SpecContext) {
				Expect(compileWithHostImports(ctx, `
				import math
				func compute() f64 {
					s series f64 := [1.5, 2.5]
					a := math.abs(s)
					return 1.0
				}`, nil)).Error().To(MatchError(ContainSubstring(
					"math.abs requires a number, got series f64",
				)))
			})
		})

		// Deprecated: bare now() is retained for backwards compatibility.
		// Prefer time.now(). See "Should execute time.now() via qualified name" above.
		It("Should execute bare now() (deprecated)", func(ctx SpecContext) {
			output := MustSucceed(compile(ctx, `
			func compute() i64 ns {
				return now()
			}
			`, codes.DeprecatedSymbol))

			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			compute := mod.ExportedFunction("compute")
			Expect(compute).ToNot(BeNil())

			results := MustSucceed(compute.Call(ctx))
			Expect(telem.TimeStamp(results[0])).To(Equal(cycleNow))
		})
	})
})
