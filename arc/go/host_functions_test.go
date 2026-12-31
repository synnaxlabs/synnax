// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// hostFunctionsPath is the file with each host function that a compiled program can
// call. The C++ runtime has a spec that links each of them.
const hostFunctionsPath = "../testdata/host_functions.json"

// signatures holds the WebAssembly type of host functions by module and name.
type signatures map[string]map[string]string

func (s signatures) add(module, name string, def api.FunctionDefinition) {
	if s[module] == nil {
		s[module] = make(map[string]string)
	}
	list := func(kind string, valueTypes []api.ValueType) string {
		return "(" + strings.Join(append([]string{kind}, lo.Map(
			valueTypes,
			func(t api.ValueType, _ int) string { return api.ValueTypeName(t) },
		)...), " ") + ")"
	}
	s[module][name] = list("param", def.ParamTypes()) + " " +
		list("result", def.ResultTypes())
}

// hostFunctionBodies returns the bodies of functions that use a value v of an element
// type in each form that calls a host function. Some of them do not compile.
func hostFunctionBodies(elem string) []string {
	forms := []string{
		`r := time.now()`,
		`r := time.of(x)`,
		`r := time.format(time.now())`,
		`r := "a"`,
		`r := -v`,
		`r := f"{v}"`,
		`r := f"{v:.2f}"`,
		`r := f"{v:x}"`,
		`r := f"{v:5s}"`,
		`r := str(v)`,
		`r := len(v)`,
		fmt.Sprintf(`r %s := x`, elem),
		`out = v`,
		fmt.Sprintf(`s %s $= v
			s = v`, elem),
		fmt.Sprintf(`s series %s $= [v]
			s = [v]`, elem),
		fmt.Sprintf(`s series %s $= [v]
			s[0] = v`, elem),
		fmt.Sprintf(`s series %s := []`, elem),
		`s := [v]
			s[0] = v`,
		`s := [v]
			r := s[0]`,
		`s := [v]
			r := s[0:1]`,
		`s := [v]
			r := len(s)`,
		`s := [v]
			for e := s { r := e }`,
		`s := [v]
			r := -s`,
		`s := [v]
			r := not s`,
		`s := [1.0]
			r := s[v]`,
		fmt.Sprintf(`a series %s min := [1min]
			b series %s s := [1s]
			r := a > b`, elem, elem),
		fmt.Sprintf(`a series %s min := [1min]
			b %s s := 1s
			r := a > b`, elem, elem),
		fmt.Sprintf(`a series %s min := [1min]
			b series %s s := [1s]
			r := a / b`, elem, elem),
		fmt.Sprintf(`s series %s psi := [5psi]
			r series %s Pa := s`, elem, elem),
		fmt.Sprintf(`a series %s psi := [5psi]
			b series %s Pa := [1Pa]
			r := a + b`, elem, elem),
		fmt.Sprintf(`s series %s Pa := [5Pa]
			r series %s psi := s`, elem, elem),
		fmt.Sprintf(`s %s psi := 5psi
			r %s Pa := s`, elem, elem),
	}
	ops := []string{
		"+", "-", "*", "/", "%", "^", "==", "!=", "<", "<=", ">", ">=", "and", "or",
	}
	bodies := make([]string, 0, len(forms)+4*len(ops)+9)
	bodies = append(bodies, forms...)
	for _, op := range []string{"+", "-", "*"} {
		for _, operands := range []string{"xs %[2]s ys", "xs %[2]s b", "a %[2]s ys"} {
			bodies = append(bodies, fmt.Sprintf(`a %[1]s min := 1min
			b %[1]s s := 1s
			xs series %[1]s min := [1min]
			ys series %[1]s s := [1s]
			r := `+operands, elem, op))
		}
	}
	for _, op := range ops {
		bodies = append(
			bodies,
			fmt.Sprintf(`r := v %s v`, op),
			fmt.Sprintf(`s := [v]
			r := s %s s`, op),
			fmt.Sprintf(`s := [v]
			r := s %s v`, op),
			fmt.Sprintf(`s := [v]
			r := v %s s`, op),
		)
	}
	return bodies
}

var _ = Describe("Host functions", func() {
	// exported returns the host functions of the Go runtime.
	exported := func(ctx context.Context) signatures {
		GinkgoHelper()
		h := newFlowHarness(ctx, "x -> out", telem.Float64T, telem.Float64T)
		defer h.Close(ctx)
		found := make(signatures)
		for _, module := range []string{
			"channels", "error", "math", "series", "stateful", "strings", "time",
		} {
			for name, def := range h.wasmRT.Module(module).
				ExportedFunctionDefinitions() {
				found.add(module, name, def)
			}
		}
		return found
	}

	// imported adds the host functions that source calls to found. It does nothing for
	// a source that does not compile.
	imported := func(
		ctx context.Context,
		rt wazero.Runtime,
		found signatures,
		source string,
		elem types.Type,
	) {
		GinkgoHelper()
		syms := channelSymbols(
			map[string]channelDef{"x": {elem, 100}, "out": {elem, 200}},
		)
		ambient := stl.NewSymbols()
		for i := range syms {
			ambient = append(ambient, &syms[i])
		}
		prog, err := arc.CompileText(
			ctx, arc.Text{Raw: source}, symbol.NewRoot(nil, ambient),
		)
		if err != nil {
			return
		}
		guest := MustSucceed(rt.CompileModule(ctx, prog.WASM))
		for _, def := range guest.ImportedFunctions() {
			module, name, _ := def.Import()
			found.add(module, name, def)
		}
	}

	It("Should export each host function that a program calls", func(ctx SpecContext) {
		rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
		DeferCleanup(func(ctx SpecContext) error { return rt.Close(ctx) })
		called := make(signatures)
		for _, dt := range []telem.DataType{
			telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T,
			telem.Uint8T, telem.Uint16T, telem.Uint32T, telem.Uint64T,
			telem.Float32T, telem.Float64T, telem.BooleanT, telem.StringT,
		} {
			elem := types.FromTelem(dt)
			for _, body := range hostFunctionBodies(elem.String()) {
				imported(ctx, rt, called, fmt.Sprintf(`
					import time
					func f() {v %s} {
						%s
					}
					x -> f()`, elem, body), elem)
			}
		}
		exports := exported(ctx)
		for module, functions := range called {
			for name, signature := range functions {
				Expect(exports[module]).To(HaveKeyWithValue(name, signature))
			}
		}

		By("Calling each host function, so that the forms above miss none")
		for module, functions := range exports {
			for name := range functions {
				if module == "error" || strings.HasPrefix(name, "neg_") {
					// The compiler calls none of these.
					Expect(called[module]).ToNot(HaveKey(name))
				} else {
					Expect(called[module]).To(HaveKey(name))
				}
			}
		}

		By("Keeping the file that the C++ runtime links")
		data := append(MustSucceed(json.Marshal(
			called, jsontext.WithIndent("  "), json.Deterministic(true),
		)), '\n')
		if os.Getenv("UPDATE_HOST_FUNCTIONS") == "1" {
			Expect(os.WriteFile(hostFunctionsPath, data, 0o644)).To(Succeed())
			return
		}
		Expect(data).To(
			MatchJSON(MustSucceed(os.ReadFile(hostFunctionsPath))),
			"rerun with UPDATE_HOST_FUNCTIONS=1 to write the file",
		)
	})
})
