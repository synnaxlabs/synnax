// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	"context"
	"fmt"
	"regexp"
	"sync"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	. "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/symbol"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
)

type reportCall struct {
	variant     status.Variant
	message     string
	description string
}

type recordingReporter struct {
	mu    sync.Mutex
	calls []reportCall
}

func (r *recordingReporter) report(
	_ context.Context,
	v status.Variant,
	m string,
	d string,
) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, reportCall{variant: v, message: m, description: d})
}

func (r *recordingReporter) get() []reportCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]reportCall, len(r.calls))
	copy(out, r.calls)
	return out
}

// newModule builds a Module without WASM wiring (covered C++-side).
func newModule(ctx context.Context, reporter *recordingReporter) node.Factory {
	GinkgoHelper()
	return MustSucceed(arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
		Status:   statSvc,
		Reporter: reporter.report,
	}))
}

// set declares the native's input shape for building test configs. Configs are
// built directly from IR (graph.Analyze rejects unwired ExecBoth nodes).
var set = NodeSpec{
	Type:    "set",
	Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.String()}},
	Inputs: types.Params{
		{Name: "key_or_name", Type: types.String()},
		{Name: "message", Type: types.String()},
		{Name: "variant", Type: types.String()},
	},
}

var _ = Describe("Symbols", func() {
	statusModule := func() *symbol.Symbol {
		for _, s := range arcstatus.NewSymbols() {
			if s.Kind == symbol.KindModule && s.Name == "status" {
				return s
			}
		}
		return nil
	}

	Describe("Module shape", func() {
		It("Should expose a single 'status' module", func() {
			mod := statusModule()
			Expect(mod).ToNot(BeNil())
			Expect(mod.Name).To(Equal("status"))
			Expect(mod.Kind).To(Equal(symbol.KindModule))
		})

		It("Should expose set as the only member", func() {
			children := statusModule().Children()
			names := make([]string, len(children))
			for i, c := range children {
				names[i] = c.Name
			}
			Expect(names).To(ConsistOf("set"))
		})

		It("Should not expose a deprecated bare set_status symbol", func() {
			for _, s := range arcstatus.NewSymbols() {
				Expect(s.Name).ToNot(Equal("set_status"))
			}
		})
	})

	Describe("Type Signature", func() {
		Describe("status.set", func() {
			var sym *symbol.Symbol
			BeforeEach(func() { sym = statusModule().FindChild("set") })

			It("Should be a KindFunction with ExecBoth", func() {
				Expect(sym).ToNot(BeNil())
				Expect(sym.Kind).To(Equal(symbol.KindFunction))
				Expect(sym.Exec).To(Equal(symbol.ExecBoth))
			})

			It("Should be a function type", func() {
				Expect(sym.Type.Kind).To(Equal(types.KindFunction))
			})

			It("Should have three string input parameters", func() {
				Expect(sym.Type.Inputs).To(HaveLen(3))
				Expect(sym.Type.Inputs[0].Name).To(Equal("key_or_name"))
				Expect(sym.Type.Inputs[0].Type).To(Equal(types.String()))
				Expect(sym.Type.Inputs[1].Name).To(Equal("message"))
				Expect(sym.Type.Inputs[1].Type).To(Equal(types.String()))
				Expect(sym.Type.Inputs[2].Name).To(Equal("variant"))
				Expect(sym.Type.Inputs[2].Type).To(Equal(types.String()))
			})

			It(
				"Should be TriggerOnly (activated by an upstream wire, no bound input)",
				func() {
					Expect(sym.Trigger).To(Equal(symbol.TriggerOnly))
				},
			)

			It("Should have one string output named ir.DefaultOutputParam", func() {
				Expect(sym.Type.Outputs).To(HaveLen(1))
				Expect(sym.Type.Outputs[0].Name).To(Equal(ir.DefaultOutputParam))
				Expect(sym.Type.Outputs[0].Type).To(Equal(types.String()))
			})
		})
	})
})

var _ = Describe("Module", func() {
	var (
		mod node.Factory
		rep *recordingReporter
	)
	BeforeEach(func(ctx SpecContext) {
		rep = &recordingReporter{}
		mod = newModule(ctx, rep)
	})

	Describe("Construction", func() {
		It(
			"Should construct without WASM wiring when rat is nil",
			func() {
				Expect(mod).ToNot(BeNil())
			},
		)

		It(
			"Should wire host functions when a wazero runtime is provided",
			func(ctx SpecContext) {
				rt := wazero.NewRuntimeWithConfig(
					ctx,
					wazero.NewRuntimeConfigCompiler(),
				)
				defer func() { Expect(rt.Close(ctx)).To(Succeed()) }()
				wired := MustSucceed(arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
					Status:   statSvc,
					Strings:  stlstrings.NewProgramState(),
					Runtime:  rt,
					Reporter: rep.report,
				}))
				Expect(wired).ToNot(BeNil())
			},
		)

		It(
			"Should error when the runtime can't instantiate the host module",
			func(ctx SpecContext) {
				rt := wazero.NewRuntimeWithConfig(
					ctx,
					wazero.NewRuntimeConfigCompiler(),
				)
				defer func() { Expect(rt.Close(ctx)).To(Succeed()) }()
				MustSucceed(arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
					Status:   statSvc,
					Strings:  stlstrings.NewProgramState(),
					Runtime:  rt,
					Reporter: rep.report,
				}))
				Expect(arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
					Status:   statSvc,
					Strings:  stlstrings.NewProgramState(),
					Runtime:  rt,
					Reporter: rep.report,
				})).Error().To(MatchError(ContainSubstring("status")))
			},
		)
	})

	Describe("Create", func() {
		It("Should return ErrNotFound for an unrecognized type", func() {
			cfg := node.Config{Node: ir.Node{Type: "wrong_type"}}
			Expect(mod.Create(cfg)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should construct a set node from valid inputs", func() {
			n := MustSucceed(mod.Create(set.Config("alarm", "msg", "info")))
			Expect(n).ToNot(BeNil())
			Expect(func() { n.Reset(node.Context{}) }).ToNot(Panic())
			// Output(0) hasn't been written yet; truthiness reads the empty cache.
			Expect(n.IsOutputTruthy(0)).To(BeFalse())
		})

		// Missing input returns an error instead of panicking on unchecked assertion.
		It(
			"Should return a clean error when set inputs are missing key_or_name",
			func() {
				cfg := node.Config{
					Node: ir.Node{Type: "set", Inputs: types.Params{
						{Name: "message", Type: types.String(), Value: "x"},
						{Name: "variant", Type: types.String(), Value: "info"},
					}},
				}
				Expect(mod.Create(cfg)).Error().
					To(MatchError(ContainSubstring("status.set inputs")))
			},
		)

		It(
			"Should return a clean error when set inputs are missing variant",
			func() {
				cfg := node.Config{
					Node: ir.Node{Type: "set", Inputs: types.Params{
						{Name: "key_or_name", Type: types.String(), Value: "x"},
						{Name: "message", Type: types.String(), Value: "y"},
					}},
				}
				Expect(mod.Create(cfg)).Error().
					To(MatchError(ContainSubstring("status.set inputs")))
			},
		)
	})
})

var _ = Describe("setNode.Next", func() {
	var (
		mod node.Factory
		rep *recordingReporter
	)
	BeforeEach(func(ctx SpecContext) {
		rep = &recordingReporter{}
		mod = newModule(ctx, rep)
	})

	build := func(keyOrName, message, variant string) (node.Node, *node.State) {
		GinkgoHelper()
		cfg := set.Config(keyOrName, message, variant)
		n := MustSucceed(mod.Create(cfg))
		return n, cfg.State
	}

	nodeCtx := func(ctx context.Context) node.Context {
		return node.Context{Context: ctx, MarkChanged: func(int) {}}
	}

	It("Should read a var-bound message at fire time", func(ctx SpecContext) {
		name := "var_msg_" + uuid.New().String()
		cfg := set.Config(name, VarOf("live message"), "info")
		n := MustSucceed(mod.Create(cfg))
		n.Next(nodeCtx(ctx))

		newKey := cfg.State.Output(0).Unmarshal[string]()[0]
		var st status.Status[any]
		Expect(statSvc.NewRetrieve[any]().Where(status.MatchKeys[any](newKey)).
			Entry(&st).Exec(ctx, db)).To(Succeed())
		Expect(st.Message).To(Equal("live message"))
		Expect(rep.get()).To(BeEmpty())
	})

	It(
		"Should upsert a new UUID-keyed row by name when none exists",
		func(ctx SpecContext) {
			name := "next_new_" + uuid.New().String()
			n, state := build(name, "All good", "success")
			before := telem.Now()
			n.Next(nodeCtx(ctx))

			out := *state.Output(0)
			keys := out.Unmarshal[string]()
			Expect(keys).To(HaveLen(1))
			newKey := keys[0]
			MustSucceed(uuid.Parse(newKey))
			Expect(newKey).ToNot(Equal(name))

			var s status.Status[any]
			Expect(
				statSvc.NewRetrieve[any]().
					Where(status.MatchKeys[any](newKey)).
					Entry(&s).
					Exec(ctx, db),
			).To(Succeed())
			Expect(s.Key).To(Equal(newKey))
			Expect(s.Name).To(Equal(name))
			Expect(s.Variant).To(Equal(status.VariantSuccess))
			Expect(s.Message).To(Equal("All good"))
			Expect(s.Time).To(BeNumerically(">=", before))

			outTime := *state.OutputTime(0)
			Expect(outTime.Len()).To(Equal(int64(1)))
		},
	)

	It(
		"Should report a truthy output on success so a sequence step advances",
		func(ctx SpecContext) {
			name := "next_truthy_" + uuid.New().String()
			ok, _ := build(name, "msg", "info")
			ok.Next(nodeCtx(ctx))
			Expect(ok.IsOutputTruthy(0)).To(BeTrue())

			failed, _ := build("", "msg", "info")
			failed.Next(nodeCtx(ctx))
			Expect(failed.IsOutputTruthy(0)).To(BeFalse())
		},
	)

	It("Should update an existing row by name (single match)", func(ctx SpecContext) {
		name := "next_single_" + uuid.New().String()
		existingKey := uuid.New().String()
		Expect(setStatus(ctx, &status.Status[any]{
			Key:     existingKey,
			Name:    name,
			Variant: status.VariantInfo,
			Message: "orig",
			Time:    telem.Now(),
		})).To(Succeed())

		n, _ := build(name, "updated", "warning")
		n.Next(nodeCtx(ctx))

		var s status.Status[any]
		Expect(
			statSvc.NewRetrieve[any]().
				Where(status.MatchKeys[any](existingKey)).
				Entry(&s).
				Exec(ctx, db),
		).To(Succeed())
		Expect(s.Variant).To(Equal(status.VariantWarning))
		Expect(s.Message).To(Equal("updated"))
	})

	It("Should update an existing row by UUID key", func(ctx SpecContext) {
		key := uuid.New().String()
		Expect(setStatus(ctx, &status.Status[any]{
			Key:     key,
			Name:    "by_uuid",
			Variant: status.VariantInfo,
			Message: "orig",
			Time:    telem.Now(),
		})).To(Succeed())

		n, state := build(key, "via uuid", "error")
		n.Next(nodeCtx(ctx))

		Expect(state.Output(0).Unmarshal[string]()).To(Equal([]string{key}))

		var s status.Status[any]
		Expect(
			statSvc.NewRetrieve[any]().
				Where(status.MatchKeys[any](key)).
				Entry(&s).
				Exec(ctx, db),
		).To(Succeed())
		Expect(s.Variant).To(Equal(status.VariantError))
		Expect(s.Message).To(Equal("via uuid"))
	})

	It(
		"Should produce non-decreasing timestamps on successive Next calls",
		func(ctx SpecContext) {
			name := "next_time_" + uuid.New().String()
			n, state := build(name, "msg", "info")
			nctx := nodeCtx(ctx)
			n.Next(nctx)
			first := state.OutputTime(0).ValueAt[telem.TimeStamp](0)
			n.Next(nctx)
			second := state.OutputTime(0).ValueAt[telem.TimeStamp](0)
			Expect(second).To(BeNumerically(">=", first))
		},
	)

	It("Should warn and not write when the variant is unknown", func(ctx SpecContext) {
		name := "next_iv_" + uuid.New().String()
		n, state := build(name, "msg", "not_a_real_variant")
		n.Next(nodeCtx(ctx))

		calls := rep.get()
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].variant).To(Equal(status.VariantWarning))
		Expect(calls[0].message).To(Equal("Failed to set status"))
		Expect(calls[0].description).To(ContainSubstring("Invalid status variant"))

		Expect(statSvc.NewRetrieve[any]().Where(status.MatchKeys[any](name)).
			Entry(&status.Status[any]{}).
			Exec(ctx, db)).To(MatchError(query.ErrNotFound))

		// On invalid variant, Output(0) carries a single empty-string sample.
		Expect(state.Output(0).Unmarshal[string]()).To(Equal([]string{""}))
	})

	It("Should reject upper-cased variants as case-sensitive", func(ctx SpecContext) {
		name := "next_iv_case_" + uuid.New().String()
		n, _ := build(name, "msg", "SUCCESS")
		n.Next(nodeCtx(ctx))
		calls := rep.get()
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].message).To(Equal("Failed to set status"))
		Expect(calls[0].description).To(ContainSubstring("Invalid status variant"))
	})

	It(
		"Should warn on multi-match, update the first match, and report the resolved key",
		func(ctx SpecContext) {
			name := "next_multi_" + uuid.New().String()
			k1, k2 := uuid.New().String(), uuid.New().String()
			Expect(setStatus(ctx, &status.Status[any]{
				Key:     k1,
				Name:    name,
				Variant: status.VariantInfo,
				Message: "first",
				Time:    telem.Now(),
			})).To(Succeed())
			Expect(setStatus(ctx, &status.Status[any]{
				Key:     k2,
				Name:    name,
				Variant: status.VariantInfo,
				Message: "second",
				Time:    telem.Now(),
			})).To(Succeed())

			n, state := build(name, "now updated", "warning")
			n.Next(nodeCtx(ctx))

			calls := rep.get()
			Expect(calls).To(HaveLen(1))
			Expect(calls[0].variant).To(Equal(status.VariantWarning))
			Expect(calls[0].message).To(Equal("Found duplicate status names"))

			resolvedRows := state.Output(0).Unmarshal[string]()
			Expect(resolvedRows).To(HaveLen(1))
			Expect(resolvedRows[0]).To(SatisfyAny(Equal(k1), Equal(k2)))
			Expect(calls[0].description).To(Equal(fmt.Sprintf(
				"Several statuses are named %q. Updated the first match, %s. Give "+
					"each status a unique name, or set it by key.",
				name,
				resolvedRows[0],
			)))

			// Only one row picked up the new variant.
			var rows []status.Status[any]
			Expect(
				statSvc.NewRetrieve[any]().
					Where(status.MatchKeys[any](k1, k2)).
					Entries(&rows).
					Exec(ctx, db),
			).To(Succeed())
			Expect(rows).To(ConsistOf(
				HaveField("Variant", status.VariantWarning),
				HaveField("Variant", status.VariantInfo),
			))
		},
	)

	It(
		"Should warn with the service error when the service returns an error",
		func(ctx SpecContext) {
			// Empty keyOrName trips the service-side required-input validation guard.
			n, state := build("", "msg", "info")
			n.Next(nodeCtx(ctx))

			calls := rep.get()
			Expect(calls).To(HaveLen(1))
			Expect(calls[0].variant).To(Equal(status.VariantWarning))
			Expect(calls[0].message).To(Equal("Failed to set status"))
			Expect(calls[0].description).To(Equal("key_or_name is required."))

			Expect(
				state.Output(0).Unmarshal[string](),
			).To(Equal([]string{""}))
		},
	)
})

var _ = Describe("Analyzer hooks", func() {
	// Exercise compile-time variant validation through text.Analyze.
	channels := []symbol.Symbol{
		{Name: "sensor", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 1},
		{
			Name: "output",
			Kind: symbol.KindChannel,
			Type: types.WriteChan(types.U8()),
			ID:   2,
		},
	}
	buildRoot := func() *symbol.Symbol {
		root := symboltestutil.NewRoot(nil, channels...)
		for _, s := range arcstatus.NewSymbols() {
			root.Parent.AddChild(s)
		}
		return root
	}

	analyzeOK := func(ctx context.Context, src string) bool {
		GinkgoHelper()
		parsed := MustSucceed(text.Parse(text.Text{Raw: src}))
		_, diags := text.Analyze(ctx, parsed, buildRoot())
		return diags.Ok()
	}

	expectInvalidVariantError := func(ctx context.Context, src, badVariant string) {
		GinkgoHelper()
		parsed := MustSucceed(text.Parse(text.Text{Raw: src}))
		_, diags := text.Analyze(ctx, parsed, buildRoot())
		Expect(diags.Ok()).To(BeFalse())
		errs := diags.Errors()
		Expect(errs).ToNot(BeEmpty())
		found := false
		for _, e := range errs {
			if regexp.MustCompile(regexp.QuoteMeta(badVariant) + `.*not a valid status variant`).
				MatchString(e.Message) {
				Expect(e.Code).To(Equal(codes.FuncArgValue.Code))
				found = true
				break
			}
		}
		Expect(
			found,
		).To(BeTrue(), "expected an invalid-variant diagnostic mentioning %q, got: %+v", badVariant, errs)
	}

	Describe("flow form, via analyzeStatusSetArguments", func() {
		It("Should flag an invalid variant in a named argument", func(ctx SpecContext) {
			expectInvalidVariantError(
				ctx,
				"import status\nsensor -> status.set(key_or_name=\"alarm\", message=\"bad\", variant=\"bogus\")",
				"bogus",
			)
		})

		It(
			"Should reject upper-cased variants (case-sensitive)",
			func(ctx SpecContext) {
				expectInvalidVariantError(
					ctx,
					"import status\nsensor -> status.set(key_or_name=\"alarm\", message=\"bad\", variant=\"SUCCESS\")",
					"SUCCESS",
				)
			},
		)

		It("Should accept a valid variant", func(ctx SpecContext) {
			// Variant hook only; trigger type wiring is orthogonal (not on this
			// branch).
			parsed := MustSucceed(
				text.Parse(
					text.Text{
						Raw: "import status\nsensor -> status.set(key_or_name=\"alarm\", message=\"ok\", variant=\"success\")",
					},
				),
			)
			_, diags := text.Analyze(ctx, parsed, buildRoot())
			for _, e := range diags.Errors() {
				Expect(e.Message).ToNot(ContainSubstring("not a valid status variant"))
			}
		})

		It("Should not flag a missing variant entry", func(ctx SpecContext) {
			// No variant key set; analyzer skips silently. We only assert that no
			// "not a valid variant" diagnostic fires.
			parsed := MustSucceed(
				text.Parse(
					text.Text{
						Raw: "import status\nsensor -> status.set(key_or_name=\"a\", message=\"b\")",
					},
				),
			)
			_, diags := text.Analyze(ctx, parsed, buildRoot())
			for _, e := range diags.Errors() {
				Expect(e.Message).ToNot(ContainSubstring("not a valid status variant"))
			}
		})

		It(
			"Should flag an invalid variant in an anonymous (positional) argument",
			func(ctx SpecContext) {
				expectInvalidVariantError(
					ctx,
					"import status\nsensor -> status.set(\"alarm\", \"bad\", \"bogus\")",
					"bogus",
				)
			},
		)

		It(
			"Should accept a valid variant in an anonymous (positional) argument",
			func(ctx SpecContext) {
				parsed := MustSucceed(
					text.Parse(
						text.Text{
							Raw: "import status\nsensor -> status.set(\"alarm\", \"ok\", \"success\")",
						},
					),
				)
				_, diags := text.Analyze(ctx, parsed, buildRoot())
				for _, e := range diags.Errors() {
					Expect(
						e.Message,
					).ToNot(ContainSubstring("not a valid status variant"))
				}
			},
		)

		It(
			"Should not flag positional arguments that omit the variant slot",
			func(ctx SpecContext) {
				parsed := MustSucceed(
					text.Parse(
						text.Text{
							Raw: "import status\nsensor -> status.set(\"a\", \"b\")",
						},
					),
				)
				_, diags := text.Analyze(ctx, parsed, buildRoot())
				for _, e := range diags.Errors() {
					Expect(
						e.Message,
					).ToNot(ContainSubstring("not a valid status variant"))
				}
			},
		)
	})

	Describe("func form, via analyzeStatusSetArguments", func() {
		It("Should flag an invalid variant in a call", func(ctx SpecContext) {
			expectInvalidVariantError(
				ctx,
				"import status\nfunc body() { status.set(\"alarm\", \"bad\", \"bogus\") }",
				"bogus",
			)
		})

		It("Should accept a valid variant in a call", func(ctx SpecContext) {
			Expect(analyzeOK(
				ctx,
				"import status\nfunc body() { status.set(\"alarm\", \"ok\", \"success\") }",
			)).To(BeTrue())
		})

		It("Should not flag a call with fewer than 3 args", func(ctx SpecContext) {
			parsed := MustSucceed(
				text.Parse(
					text.Text{
						Raw: "import status\nfunc body() { status.set(\"a\", \"b\") }",
					},
				),
			)
			_, diags := text.Analyze(ctx, parsed, buildRoot())
			for _, e := range diags.Errors() {
				Expect(e.Message).ToNot(ContainSubstring("not a valid status variant"))
			}
		})
	})

	Describe("checkVariantLiteral (non-literal variant expressions)", func() {
		It("Should not flag a non-string-literal variant", func(ctx SpecContext) {
			parsed := MustSucceed(
				text.Parse(
					text.Text{
						Raw: "import status\nsensor -> status.set(key_or_name=\"a\", message=\"b\", variant=42)",
					},
				),
			)
			_, diags := text.Analyze(ctx, parsed, buildRoot())
			for _, e := range diags.Errors() {
				Expect(e.Message).ToNot(ContainSubstring("not a valid status variant"))
			}
		})
	})
})

var _ = Describe("WASM host functions", func() {
	var (
		rt   *Runtime
		strs *stlstrings.ProgramState
		rep  *recordingReporter
	)

	BeforeEach(func(ctx SpecContext) {
		rt = NewRuntime(ctx)
		strs = stlstrings.NewProgramState()
		rep = &recordingReporter{}
		MustSucceed(arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
			Status:   statSvc,
			Strings:  strs,
			Runtime:  rt.Underlying(),
			Reporter: rep.report,
		}))
		rt.Passthrough(ctx, "status")
	})

	AfterEach(func(ctx SpecContext) {
		Expect(rt.Close(ctx)).To(Succeed())
	})

	Describe("set", func() {
		It(
			"Should upsert a status and return a non-zero handle resolving to the key",
			func(ctx SpecContext) {
				name := "wasm_set_" + uuid.New().String()
				keyH := strs.Create(name)
				msgH := strs.Create("from wasm")
				varH := strs.Create("info")

				res := rt.Call(ctx, "status", "set",
					U32(keyH), U32(msgH), U32(varH))
				out := AsU32(res[0])
				Expect(out).ToNot(BeZero())
				newKey := MustBeOK(strs.Get(out))
				MustSucceed(uuid.Parse(newKey))
				Expect(newKey).ToNot(Equal(name))

				var s status.Status[any]
				Expect(
					statSvc.NewRetrieve[any]().
						Where(status.MatchKeys[any](newKey)).
						Entry(&s).
						Exec(ctx, db),
				).To(Succeed())
				Expect(s.Name).To(Equal(name))
				Expect(s.Variant).To(Equal(status.VariantInfo))
				Expect(s.Message).To(Equal("from wasm"))
			},
		)

		It(
			"Should warn and return 0 on an invalid key_or_name handle",
			func(ctx SpecContext) {
				msgH := strs.Create("m")
				varH := strs.Create("info")
				res := rt.Call(ctx, "status", "set",
					U32(9999), U32(msgH), U32(varH))
				Expect(AsU32(res[0])).To(Equal(uint32(0)))
				calls := rep.get()
				Expect(calls).To(HaveLen(1))
				Expect(calls[0].variant).To(Equal(status.VariantWarning))
				Expect(calls[0].message).To(Equal("Failed to set status"))
				Expect(
					calls[0].description,
				).To(Equal("The Arc runtime passed an invalid string handle."))
			},
		)

		It(
			"Should warn and return 0 on an invalid message handle",
			func(ctx SpecContext) {
				keyH := strs.Create("wasm_msg_h_" + uuid.New().String())
				varH := strs.Create("info")
				res := rt.Call(ctx, "status", "set",
					U32(keyH), U32(9999), U32(varH))
				Expect(AsU32(res[0])).To(Equal(uint32(0)))
				Expect(rep.get()).To(HaveLen(1))
			},
		)

		It(
			"Should warn and return 0 on an invalid variant handle",
			func(ctx SpecContext) {
				keyH := strs.Create("wasm_var_h_" + uuid.New().String())
				msgH := strs.Create("m")
				res := rt.Call(ctx, "status", "set",
					U32(keyH), U32(msgH), U32(9999))
				Expect(AsU32(res[0])).To(Equal(uint32(0)))
				Expect(rep.get()).To(HaveLen(1))
			},
		)
	})
})
