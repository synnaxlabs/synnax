// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"testing"

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/tetratelabs/wazero"
)

func fuzzChannel(name string, id int, t types.Type) symbol.Symbol {
	return symbol.Symbol{
		Name: name,
		Kind: symbol.KindChannel,
		Type: types.Chan(t),
		ID:   id,
	}
}

// FuzzCompileText asserts that no source makes the analyzer or the compiler panic, and
// that a source that compiles gives a valid WASM module.
func FuzzCompileText(f *testing.F) {
	for _, source := range []string{
		"",
		"sensor -> command",
		"func double() {v f32} f32 {\n\treturn v * 2\n}\nsensor -> double() -> command",
		"func count() {v f32} i64 {\n\tn i64 $= 0\n\tn += 1\n\treturn n\n}\n" +
			"sensor -> count() -> total",
		"func split() {v f32} (a f32, b i64) {\n\tif v > 1 {\n\t\ta = v\n\t} else {\n" +
			"\t\tb = i64(v)\n\t}\n}\nsensor -> split() -> {a: command, b: total}",
		"func sum() {v f32} f32 {\n\ts := [1.0, 2.0, 3.0]\n\tr f64 := 0\n" +
			"\tfor i, x := s {\n\t\tif i == 1 { continue }\n\t\tr += x ^ 2\n\t}\n" +
			"\treturn f32(r) + v\n}\nsensor -> sum() -> command",
		"func size() {s str} i64 { return len(s + \"!\") }\nlabel -> size() -> total",
		"struct Point {x f32, y f32}\np := Point{x = 1, y = 2}\n" +
			"sensor * p.x + p.y -> command",
		"import time\nauthority 200\ntime.interval(1s) -> start",
		"start => main()\nsequence main() {\n\tstage press {\n\t\t1 -> command\n" +
			"\t\tsensor > 50 => next\n\t}\n\tstage stop {\n\t\t0 -> command\n\t}\n}",
		"sequence main(limit f32, in chan f32, out chan f32) {\n\thigh := limit * 2\n" +
			"\tstage a {\n\t\tin > high => next\n\t}\n\tstage b {\n" +
			"\t\tin + limit -> out\n\t}\n}\n" +
			"start => main(limit=5, in=sensor, out=command)",
		"sensor * 2 + 1 -> command\nf\"{sensor:.2f}\" -> label",
	} {
		f.Add(source)
	}
	runtime := wazero.NewRuntimeWithConfig(
		f.Context(),
		wazero.NewRuntimeConfigInterpreter(),
	)
	resolver := StaticResolver{
		fuzzChannel("sensor", 1, types.F32()),
		fuzzChannel("command", 2, types.F32()),
		fuzzChannel("total", 3, types.I64()),
		fuzzChannel("start", 4, types.U8()),
		fuzzChannel("label", 5, types.String()),
	}
	f.Fuzz(func(t *testing.T, source string) {
		program, err := arc.CompileText(
			t.Context(),
			arc.Text{Raw: source},
			NewRoot(resolver),
		)
		if err != nil {
			return
		}
		module, err := runtime.CompileModule(t.Context(), program.WASM)
		if err != nil {
			t.Fatalf("invalid WASM for %q: %v", source, err)
		}
		if err = module.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}
