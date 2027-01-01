// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp_test

import (
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("NewDocumentRoot", func() {
	var (
		programURI = uri.URI("arc://automation/arc:a/1")
		blockURI   = generateBlockURI("check")
		sensor     = symbol.Symbol{
			Name: "sensor",
			Type: types.Chan(types.F32()),
			Kind: symbol.KindChannel,
			ID:   1,
		}
		inStand = symbol.Symbol{
			Name: "stand.sensor",
			Type: types.Chan(types.F32()),
			Kind: symbol.KindChannel,
			ID:   2,
		}
		newRoot = func() *symbol.Symbol {
			return NewRoot(StaticResolver{sensor, inStand})
		}
	)
	// open opens content at docURI on a server whose analyses take the root of newRoot
	// and check, and returns the server and its client.
	open := func(
		ctx context.Context,
		docURI uri.URI,
		content string,
		check lsp.Check,
	) (*lsp.Server, *MockClient) {
		GinkgoHelper()
		server, _, client := SetupTestServerWithClient(lsp.Config{
			NewRoot: newRoot,
			NewDocumentRoot: func(
				context.Context,
				uri.URI,
			) (*symbol.Symbol, lsp.Check, error) {
				return newRoot(), check, nil
			},
		})
		OpenArcDocument(server, ctx, docURI, content)
		return server, client
	}
	// refuse returns a check that refuses each read of sensor at the range that Locate
	// gives it.
	refuse := func(_ context.Context, a lsp.Analysis) error {
		var diag diagnostics.Diagnostics
		for _, r := range a.Locate("sensor") {
			diag.Add(diagnostics.Diagnostic{
				Severity: protocol.DiagnosticSeverityError,
				Message:  "refused",
			}.WithRange(r.Start, r.End))
		}
		return &diag
	}
	// at returns the range of the characters from start to end of line.
	at := func(line, start, end uint32) protocol.Range {
		return protocol.Range{
			Start: protocol.Position{Line: line, Character: start},
			End:   protocol.Position{Line: line, Character: end},
		}
	}

	DescribeTable(
		"Should build the root of each analysis for the URI of the document",
		func(ctx SpecContext, docURI uri.URI, content string) {
			var got atomic.Value
			server, _, _ := SetupTestServerWithClient(lsp.Config{
				NewRoot: newRoot,
				NewDocumentRoot: func(
					_ context.Context,
					doc uri.URI,
				) (*symbol.Symbol, lsp.Check, error) {
					got.Store(doc)
					return newRoot(), nil, nil
				},
			})
			OpenArcDocument(server, ctx, docURI, content)
			Expect(got.Load()).To(Equal(docURI))
		},
		Entry("a program", programURI, "func f() f32 { return sensor }"),
		Entry("a function block", blockURI, "return sensor"),
	)

	Describe("Completion and hover of a name", func() {
		// unparsed holds a body that does not close, so an analysis gives no symbols.
		const unparsed = "func f() f32 { return stand.sensor"
		var failed atomic.Bool
		setup := func(ctx SpecContext, content string) *lsp.Server {
			GinkgoHelper()
			failed.Store(false)
			server, _, _ := SetupTestServerWithClient(lsp.Config{
				NewRoot: func() *symbol.Symbol { return NewRoot(StaticResolver{sensor}) },
				NewDocumentRoot: func(
					_ context.Context,
					doc uri.URI,
				) (*symbol.Symbol, lsp.Check, error) {
					Expect(doc).To(Equal(programURI))
					if failed.Load() {
						return nil, nil, errors.New("record read failed")
					}
					return newRoot(), nil, nil
				},
			})
			OpenArcDocument(server, ctx, programURI, content)
			return server
		}

		DescribeTable(
			"Should offer the channels of the root of the document",
			func(ctx SpecContext, content string) {
				server := setup(ctx, content)
				items := Completion(server, ctx, programURI, 0, 27).Items
				Expect(HasCompletion(items, "stand.sensor")).To(BeTrue())
			},
			Entry("in a text that parses", "func f() f32 { return stand.sensor }"),
			Entry("in a text that does not parse", unparsed),
		)

		It("Should hover a channel of the root of a document that does not parse", func(
			ctx SpecContext,
		) {
			server := setup(ctx, unparsed)
			Expect(HoverContents(Hover(server, ctx, programURI, 0, 30))).
				To(ContainSubstring("stand.sensor"))
		})

		It(
			"Should offer nothing and fail a hover when the root of the document fails",
			func(
				ctx SpecContext,
			) {
				server := setup(ctx, unparsed)
				failed.Store(true)
				Expect(Completion(server, ctx, programURI, 0, 27).Items).To(BeEmpty())
				Expect(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: programURI},
					Position:     protocol.Position{Line: 0, Character: 30},
				})).Error().To(MatchError("record read failed"))
			},
		)
	})

	Describe("Completion of an import path", func() {
		const content = "import limits_"
		setup := func(
			ctx SpecContext,
			newDocumentRoot func(uri.URI) (*symbol.Symbol, error),
		) []protocol.CompletionItem {
			GinkgoHelper()
			server, _, _ := SetupTestServerWithClient(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewModuleRoot(map[string]string{"limits_shared": ""})
				},
				NewDocumentRoot: func(
					_ context.Context,
					doc uri.URI,
				) (*symbol.Symbol, lsp.Check, error) {
					root, err := newDocumentRoot(doc)
					return root, nil, err
				},
			})
			OpenArcDocument(server, ctx, programURI, content)
			return Completion(server, ctx, programURI, 0, uint32(len(content))).Items
		}

		It("Should offer the modules of the root of the document", func(
			ctx SpecContext,
		) {
			items := setup(ctx, func(doc uri.URI) (*symbol.Symbol, error) {
				Expect(doc).To(Equal(programURI))
				return NewModuleRoot(map[string]string{
					"limits_own": "", "limits_shared": "",
				}), nil
			})
			Expect(items).To(HaveLen(2))
			Expect(HasCompletion(items, "limits_own")).To(BeTrue())
			Expect(HasCompletion(items, "limits_shared")).To(BeTrue())
		})

		It("Should offer no module when the root of the document fails", func(
			ctx SpecContext,
		) {
			Expect(setup(ctx, func(uri.URI) (*symbol.Symbol, error) {
				return nil, errors.New("record read failed")
			})).To(BeEmpty())
		})
	})

	DescribeTable(
		"Should locate each token that reads a channel by its bare name",
		func(ctx SpecContext, docURI uri.URI, content string, expected []protocol.Range) {
			var located []protocol.Range
			open(ctx, docURI, content, func(_ context.Context, a lsp.Analysis) error {
				located = a.Locate("sensor")
				return nil
			})
			Expect(located).To(Equal(expected))
		},
		Entry(
			"in a program",
			programURI,
			"func f() f32 {\n    return sensor + sensor\n}",
			[]protocol.Range{at(1, 11, 17), at(1, 20, 26)},
		),
		Entry(
			"in a function block, by the place in the document",
			blockURI,
			"return sensor + sensor",
			[]protocol.Range{at(0, 7, 13), at(0, 16, 22)},
		),
		Entry(
			"in a placeholder, and not as a segment of a path",
			programURI,
			"func f() {\n    s := f\"{sensor} {stand.sensor}\"\n    x := stand.sensor\n}",
			[]protocol.Range{at(1, 12, 18)},
		),
		Entry(
			"not where a variable takes the name",
			programURI,
			"func f() f64 {\n    sensor := 1.0\n    return sensor\n}",
			nil,
		),
	)

	It("Should not locate a unit with the name of a channel", func(ctx SpecContext) {
		channel := sensor
		channel.Name = "s"
		var located []protocol.Range
		server, _, _ := SetupTestServerWithClient(lsp.Config{
			NewDocumentRoot: func(
				context.Context,
				uri.URI,
			) (*symbol.Symbol, lsp.Check, error) {
				return NewRoot(StaticResolver{channel}), func(
					_ context.Context, a lsp.Analysis,
				) error {
					located = a.Locate("s")
					return nil
				}, nil
			},
		})
		OpenArcDocument(server, ctx, programURI,
			"func f() f32 {\n    v f64 m/s := 2.0\n    t := 3s\n    return s\n}")
		Expect(located).To(Equal([]protocol.Range{at(3, 11, 12)}))
	})

	DescribeTable(
		"Should publish the diagnostics of the check at the ranges that Locate gives",
		func(ctx SpecContext, docURI uri.URI, content string, expected []protocol.Range) {
			_, client := open(ctx, docURI, content, refuse)
			Expect(client.Diagnostics()).To(HaveLen(len(expected)))
			for i, d := range client.Diagnostics() {
				Expect(DiagnosticMessage(d)).To(Equal("refused"))
				Expect(d.Range).To(Equal(expected[i]))
			}
		},
		Entry(
			"a program",
			programURI,
			"func f() f32 {\n    return sensor + sensor\n}",
			[]protocol.Range{at(1, 11, 17), at(1, 20, 26)},
		),
		Entry(
			"a function block",
			blockURI,
			"return sensor + sensor",
			[]protocol.Range{at(0, 7, 13), at(0, 16, 22)},
		),
	)

	DescribeTable(
		"Should let the check analyze the document with another root",
		func(ctx SpecContext, docURI uri.URI, content string) {
			_, client := open(ctx, docURI, content, func(
				_ context.Context, a lsp.Analysis,
			) error {
				Expect(a.Analyze(newRoot())).To(BeEmpty())
				diag := a.Analyze(NewRoot(StaticResolver{inStand}))
				return &diag
			})
			Expect(client.Diagnostics()).To(ConsistOf(WithTransform(
				DiagnosticMessage, ContainSubstring("undefined symbol: sensor"),
			)))
		},
		Entry("a program", programURI, "func f() f32 { return sensor }"),
		Entry("a function block", blockURI, "return sensor"),
	)

	DescribeTable(
		"Should publish no check diagnostics when NewDocumentRoot gives no check",
		func(ctx SpecContext, docURI uri.URI, content string) {
			_, client := open(ctx, docURI, content, nil)
			Expect(client.Diagnostics()).To(BeEmpty())
		},
		Entry("a program", programURI, "func f() f32 { return sensor }"),
		Entry("a function block", blockURI, "return sensor"),
	)

	It("Should publish one error diagnostic for a check error that holds no "+
		"diagnostics", func(ctx SpecContext) {
		_, client := open(
			ctx,
			programURI,
			"func f() f32 { return sensor }",
			func(context.Context, lsp.Analysis) error {
				return errors.New("check failed to read")
			},
		)
		Expect(client.Diagnostics()).To(HaveLen(1))
		Expect(client.Diagnostics()[0].Severity).
			To(Equal(protocol.DiagnosticSeverityError))
		Expect(DiagnosticMessage(client.Diagnostics()[0])).
			To(Equal("check failed to read"))
	})

	DescribeTable(
		"Should publish one error diagnostic for an error of NewDocumentRoot",
		func(ctx SpecContext, docURI uri.URI, content string) {
			server, _, client := SetupTestServerWithClient(lsp.Config{
				NewRoot: newRoot,
				NewDocumentRoot: func(
					context.Context,
					uri.URI,
				) (*symbol.Symbol, lsp.Check, error) {
					return nil, nil, errors.New("record read failed")
				},
			})
			OpenArcDocument(server, ctx, docURI, content)
			Expect(client.Diagnostics()).To(HaveLen(1))
			Expect(client.Diagnostics()[0].Severity).
				To(Equal(protocol.DiagnosticSeverityError))
			Expect(DiagnosticMessage(client.Diagnostics()[0])).
				To(Equal("record read failed"))
		},
		Entry("a program", programURI, "func f() f32 { return sensor }"),
		Entry("a function block", blockURI, "return sensor"),
	)

	DescribeTable(
		"Should check the root after the analysis records the channels of the document",
		func(ctx SpecContext, docURI uri.URI, content string) {
			var resolved atomic.Value
			server, _, _ := SetupTestServerWithClient(lsp.Config{
				NewRoot: newRoot,
				NewDocumentRoot: func(
					context.Context,
					uri.URI,
				) (*symbol.Symbol, lsp.Check, error) {
					root := newRoot()
					return root, func(context.Context, lsp.Analysis) error {
						resolved.Store(root.ResolvedChannels())
						return nil
					}, nil
				},
			})
			OpenArcDocument(server, ctx, docURI, content)
			Expect(resolved.Load()).To(Equal(map[string]uint32{
				"sensor":       uint32(sensor.ID),
				"stand.sensor": uint32(inStand.ID),
			}))
		},
		Entry("of a function block", blockURI, "return sensor + stand.sensor"),
		Entry(
			"of a program",
			programURI,
			"func f() f32 { return sensor + stand.sensor }",
		),
	)

	It("Should check an analysis that has only warnings", func(ctx SpecContext) {
		_, client := open(
			ctx,
			programURI,
			"import math\n\nfunc f() f32 { return sensor }",
			refuse,
		)
		Expect(client.Diagnostics()).To(ConsistOf(
			WithTransform(DiagnosticCode, Equal("W4000")),
			WithTransform(DiagnosticMessage, Equal("refused")),
		))
	})

	DescribeTable(
		"Should not check an analysis that has an error",
		func(ctx SpecContext, docURI uri.URI, content string) {
			var calls atomic.Int32
			_, client := open(
				ctx,
				docURI,
				content,
				func(context.Context, lsp.Analysis) error {
					calls.Add(1)
					return nil
				},
			)
			Expect(client.Diagnostics()).To(ContainElement(WithTransform(
				DiagnosticMessage,
				ContainSubstring("undefined symbol: nope"),
			)))
			Expect(calls.Load()).To(BeZero())
		},
		Entry("a program", programURI, "func f() f32 { return sensor + nope }"),
		Entry("a function block", blockURI, "return sensor + nope"),
	)
})
