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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	const ignored = channel.UnitKey(telem.UnknownUnit)
	var bar, plain, out channel.Channel
	BeforeEach(func(ctx SpecContext) {
		chs := []channel.Channel{
			{Name: "au_bar", Units: map[channel.UnitKey]string{0: "bar"}},
			{Name: "au_kelvin", Units: map[channel.UnitKey]string{0: "K"}},
			{Name: "au_plain"},
			{Name: "au_out"},
		}
		for i := range chs {
			chs[i].Virtual, chs[i].DataType = true, telem.Float64T
		}
		chs[3].DataType = telem.BooleanT
		createChannels(ctx, chs)
		bar, plain, out = chs[0], chs[2], chs[3]
	})
	create := func(ctx SpecContext, t arc.Type, name, raw string) arc.Key {
		GinkgoHelper()
		return createDeleted(ctx, newArc(t, arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		})).Base().Key
	}
	units := func(ctx context.Context, key arc.Key) []channel.UnitUse {
		GinkgoHelper()
		return retrieveArc(ctx, key).Base().Units
	}
	// used waits until the Core has stored the channels that the Arc with key uses.
	used := func(ctx SpecContext, key arc.Key, reads ...channel.Key) {
		GinkgoHelper()
		Eventually(func() []channel.Key { return retrieveArc(ctx, key).Base().Reads }).
			Should(ConsistOf(reads))
	}
	adopt := func(
		ctx context.Context,
		labels map[channel.Key]channel.UnitLabel,
		keep func(gorp.Target) bool,
	) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.AdoptUnits(ctx, tx, labels, keep)
		})).To(Succeed())
	}
	first := func(chs ...channel.Channel) map[channel.Key]channel.UnitLabel {
		labels := make(map[channel.Key]channel.UnitLabel, len(chs))
		for _, ch := range chs {
			labels[ch.Key()] = channel.UnitLabel{New: ch.UnitText()}
		}
		return labels
	}

	// late creates a channel with no unit, for an Arc that is older than the unit.
	late := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		chs := []channel.Channel{{Name: name, Virtual: true, DataType: telem.Float64T}}
		createChannels(ctx, chs)
		return chs[0]
	}
	// label gives ch its first unit, and tells no Arc.
	label := func(ctx context.Context, ch *channel.Channel, unit string) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := channelSvc.NewWriter(tx).Apply(ctx, ch.Key(),
				channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: unit}))
			return err
		})).To(Succeed())
		ch.Units = map[channel.UnitKey]string{0: unit}
	}

	Describe("CompileProgram", func() {
		It("Should convert a number with a unit to the unit of the channel", func(
			ctx SpecContext,
		) {
			converted := create(
				ctx, arc.TypeAutomation, "au_converted", "au_bar > 50psi -> au_out",
			)
			same := create(
				ctx, arc.TypeAutomation, "au_same", "au_bar > 50bar -> au_out",
			)
			bare := create(ctx, arc.TypeAutomation, "au_bare", "au_bar > 50 -> au_out")
			wasm := func(key arc.Key) []byte {
				GinkgoHelper()
				return MustSucceed(svc.CompileProgram(ctx, key)).Program.WASM
			}
			Expect(wasm(same)).To(Equal(wasm(bare)))
			Expect(wasm(converted)).ToNot(Equal(wasm(bare)))
		})

		It("Should refuse a number in a unit of another quantity", func(
			ctx SpecContext,
		) {
			key := create(
				ctx, arc.TypeAutomation, "au_refused", "au_kelvin > 50psi -> au_out",
			)
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("incompatible")))
		})

		It("Should take a number with a unit as it is beside a channel with none", func(
			ctx SpecContext,
		) {
			key := create(
				ctx, arc.TypeAutomation, "au_none", "au_plain > 50psi -> au_out",
			)
			MustSucceed(svc.CompileProgram(ctx, key))
		})

		It("Should give a module the units of its own record", func(ctx SpecContext) {
			ch := late(ctx, "au_module_late")
			module := create(
				ctx,
				arc.TypeModule,
				"au_module",
				"export func hot() bool { return au_module_late > 50psi }",
			)
			used(ctx, module, ch.Key())
			label(ctx, &ch, "K")
			key := create(ctx, arc.TypeAutomation, "au_importer",
				"import time\nimport au_module\n\n"+
					"time.interval(1s) -> au_module.hot() -> au_out")
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("incompatible")))
			adopt(ctx, first(ch), nil)
			Expect(units(ctx, module)).To(HaveLen(1))
			MustSucceed(svc.CompileProgram(ctx, key))
		})
	})

	DescribeTable("Should make a module that gives a name to a channel ignore its unit",
		func(ctx SpecContext, declaration, name string) {
			ch := late(ctx, "au_named")
			module := create(ctx, arc.TypeModule, "au_names", declaration)
			importer := create(ctx, arc.TypeAutomation, "au_reads_name",
				"import au_names\n\nau_names."+name+" > 50bar -> au_out")
			used(ctx, module, ch.Key())
			used(ctx, importer, ch.Key())
			before := MustSucceed(svc.CompileProgram(ctx, importer)).Program.WASM
			label(ctx, &ch, "psi")
			adopt(ctx, first(ch), nil)
			Expect(MustSucceed(svc.CompileProgram(ctx, importer)).Program.WASM).
				To(Equal(before))
		},
		Entry("on its own", "export limit := au_named", "limit"),
		Entry("in a struct", "export struct tank { pt chan f64 bar, }\n"+
			"export ox := tank{pt = au_named}", "ox.pt"),
	)

	It("Should read a channel that a module gives a name in the unit of the importer",
		func(ctx SpecContext) {
			ch := late(ctx, "au_named")
			module := create(
				ctx, arc.TypeModule, "au_names", "export limit := au_named",
			)
			used(ctx, module, ch.Key())
			label(ctx, &ch, "psi")
			wasm := func(name, raw string) []byte {
				GinkgoHelper()
				key := create(ctx, arc.TypeAutomation, name, raw)
				return MustSucceed(svc.CompileProgram(ctx, key)).Program.WASM
			}
			const imported = "import au_names\n\nau_names.limit > "
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.AdoptUnits(ctx, tx, first(ch), nil)
			})).To(Succeed())
			Expect(wasm("au_importer_bar", imported+"50bar -> au_out")).
				To(Equal(wasm("au_own_bar", "au_named > 50bar -> au_out")))
			Expect(wasm("au_importer_psi", imported+"50psi -> au_out")).
				To(Equal(wasm("au_own_psi", "au_named > 50psi -> au_out")))
		})

	Describe("AdoptUnits", func() {
		var (
			key arc.Key
			ch  channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			ch = late(ctx, "au_late")
			key = create(
				ctx,
				arc.TypeAutomation,
				"au_adopt",
				"au_late > 50psi or au_bar > 50psi -> au_out",
			)
			used(ctx, key, ch.Key(), bar.Key())
			label(ctx, &ch, "K")
		})

		It("Should make an automation ignore the first unit of a channel", func(
			ctx SpecContext,
		) {
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("incompatible")))
			adopt(ctx, first(ch), nil)
			Expect(units(ctx, key)).To(ConsistOf(
				channel.UnitUse{Channel: ch.Key(), Unit: ignored},
			))
			MustSucceed(svc.CompileProgram(ctx, key))
		})

		It("Should make an automation ignore the first unit of a channel it writes",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					Expect(svc.AdoptUnits(ctx, tx, map[channel.Key]channel.UnitLabel{
						out.Key(): {New: "psi"},
					}, nil)).To(Succeed())
					var a arc.Arc
					Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).
						Exec(ctx, tx)).To(Succeed())
					Expect(a.Base().Units).To(ConsistOf(
						channel.UnitUse{Channel: out.Key(), Unit: ignored},
					))
					return nil
				})).To(Succeed())
			})

		It("Should make a graph ignore the first units of the channels of its nodes",
			func(ctx SpecContext) {
				source, sink := late(ctx, "au_source"), late(ctx, "au_sink")
				graph := createDeleted(ctx, newAutomation(
					pipeBase("au_graph", source.Key(), sink.Key()),
				)).Base().Key
				MustSucceed(svc.CompileProgram(ctx, graph))
				label(ctx, &source, "K")
				label(ctx, &sink, "psi")
				Expect(svc.CompileProgram(ctx, graph)).Error().
					To(MatchError(ContainSubstring("psi")))
				adopt(ctx, first(source, sink), nil)
				Expect(units(ctx, graph)).To(ConsistOf(
					channel.UnitUse{Channel: source.Key(), Unit: ignored},
					channel.UnitUse{Channel: sink.Key(), Unit: ignored},
				))
				MustSucceed(svc.CompileProgram(ctx, graph))
				By("Dropping the unit of a channel that no node holds")
				Expect(dispatch(ctx, graph, "au", []arc.Action{
					arc.NewSetNodeInputsAction(arc.SetNodeInputsPayload{
						Key:    "source",
						Inputs: msgpack.EncodedJSON{"channel": float64(plain.Key())},
					}),
				})).To(Succeed())
				Eventually(func() []channel.UnitUse { return units(ctx, graph) }).
					Should(BeEmpty())
			})

		It("Should name each channel once", func(ctx SpecContext) {
			adopt(ctx, first(ch), nil)
			adopt(ctx, first(ch, bar), nil)
			Expect(units(ctx, key)).To(ConsistOf(
				channel.UnitUse{Channel: ch.Key(), Unit: ignored},
				channel.UnitUse{Channel: bar.Key(), Unit: ignored},
			))
		})

		DescribeTable("Should change nothing for a label that is no first unit",
			func(ctx SpecContext, label channel.UnitLabel) {
				adopt(ctx, map[channel.Key]channel.UnitLabel{bar.Key(): label}, nil)
				Expect(units(ctx, key)).To(BeEmpty())
			},
			Entry("a corrected one", channel.UnitLabel{Old: "psi", New: "bar"}),
			Entry("a removed one", channel.UnitLabel{Old: "psi"}),
		)

		It("Should change nothing for a channel that no Arc uses", func(
			ctx SpecContext,
		) {
			adopt(ctx, map[channel.Key]channel.UnitLabel{
				plain.Key(): {New: "psi"},
			}, nil)
			Expect(units(ctx, key)).To(BeEmpty())
		})

		It("Should leave an Arc that keep accepts", func(ctx SpecContext) {
			adopt(ctx, first(ch), func(holder gorp.Target) bool {
				return holder == gorp.NewTarget("arc", key)
			})
			Expect(units(ctx, key)).To(BeEmpty())
		})

		It("Should drop the unit of a channel that the text no longer names", func(
			ctx SpecContext,
		) {
			adopt(ctx, first(ch, bar), nil)
			replaceText(
				ctx,
				retrieveArc(ctx, key).Base(),
				900,
				"au",
				"au_bar > 50psi -> au_out",
			)
			Eventually(func() []channel.UnitUse { return units(ctx, key) }).
				Should(ConsistOf(channel.UnitUse{Channel: bar.Key(), Unit: ignored}))
		})
	})

	Describe("Resync", func() {
		// settled creates an Arc that reads a channel, makes it ignore the first unit
		// of the channel, psi, and returns its entries after a resync that began later.
		// The
		// resync is the one that stores the read of au_plain, which the edit adds.
		settled := func(ctx SpecContext, t arc.Type, raw string) []channel.UnitUse {
			GinkgoHelper()
			ch := late(ctx, "au_first")
			create(ctx, arc.TypeModule, "au_naming", "export limit := au_first")
			key := create(ctx, t, "au_settled", raw)
			used(ctx, key, ch.Key())
			label(ctx, &ch, "psi")
			adopt(ctx, first(ch), nil)
			line := "\nau_plain -> au_first"
			if t == arc.TypeModule {
				line = "\nfunc other() f64 { return au_plain }"
			}
			replaceText(ctx, retrieveArc(ctx, key).Base(), 901, "au", raw+line)
			used(ctx, key, ch.Key(), plain.Key())
			return units(ctx, key)
		}
		DescribeTable("Should follow a unit that changes nothing",
			func(ctx SpecContext, t arc.Type, raw string) {
				Expect(settled(ctx, t, raw)).To(BeEmpty())
			},
			Entry("beside a number", arc.TypeAutomation, "au_first > 50 -> au_out"),
			Entry("beside a number in the same unit", arc.TypeAutomation,
				"au_first > 50psi -> au_out"),
			Entry("in a function of a module", arc.TypeModule,
				"export func hot() bool { return au_first > 50 }"),
			Entry("in a name that a module gives a channel", arc.TypeModule,
				"export limit := au_first"),
		)
		DescribeTable("Should keep ignoring a unit that changes a number",
			func(ctx SpecContext, t arc.Type, raw string) {
				Expect(settled(ctx, t, raw)).To(HaveLen(1))
			},
			Entry("beside a number in another unit", arc.TypeAutomation,
				"au_first > 50bar -> au_out"),
			Entry("on its way to a channel in another unit", arc.TypeAutomation,
				"au_first -> au_bar"),
			Entry("where the text does not compile with the unit", arc.TypeAutomation,
				"au_first > 50K -> au_out"),
			Entry("in a function of a module", arc.TypeModule,
				"export func hot() bool { return au_first > 50bar }"),
			Entry("where a module does not compile with the unit", arc.TypeModule,
				"export func hot() bool { return au_first > 50K }"),
			Entry("in the name that a module gives a channel", arc.TypeAutomation,
				"import au_naming\n\nau_naming.limit > 50bar -> au_out"),
		)
	})

	Describe("Create", func() {
		It("Should keep the units of a restored Arc", func(ctx SpecContext) {
			kept := channel.UnitUse{Channel: bar.Key(), Unit: ignored}
			key := createDeleted(ctx, newArc(arc.TypeAutomation, arc.Base{
				Name: "au_restored",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "au_bar > 50K -> au_out"},
				}},
				Units: []channel.UnitUse{kept, {Channel: plain.Key(), Unit: ignored}},
			})).Base().Key
			MustSucceed(svc.CompileProgram(ctx, key))
			By("Dropping the unit of a channel that the text does not name")
			Eventually(func() []channel.UnitUse { return units(ctx, key) }).
				Should(ConsistOf(kept))
		})
	})

	Describe("Import", func() {
		It("Should keep that a program ignores a unit", func(ctx SpecContext) {
			ch := late(ctx, "au_file")
			a := newArc(arc.TypeAutomation, arc.Base{
				Name: "au_file_program",
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: "au_file > 50psi -> au_out",
				}}},
			})
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Create(ctx, &a)
			})).To(Succeed())
			key := a.Base().Key
			used(ctx, key, ch.Key())
			label(ctx, &ch, "K")
			adopt(ctx, first(ch), nil)
			env := WireRoundTrip(
				MustSucceed(svc.Export(ctx, db, arc.ResourceID(key))),
			)
			// The import lands beside the original, where the name is taken.
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Delete(ctx, key)
			})).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(
					ctx, tx, env, imex.ImportOptions{Parent: testParent},
				)
				return err
			})).To(Succeed())
			Expect(units(ctx, MustSucceed(uuid.Parse(id.Key)))).
				To(ConsistOf(channel.UnitUse{Channel: ch.Key(), Unit: ignored}))
		})
	})
})
