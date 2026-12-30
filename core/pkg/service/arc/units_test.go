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
	"encoding/json/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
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
				adopt(ctx, map[channel.Key]channel.UnitLabel{
					out.Key(): {New: "psi"},
				}, nil)
				Expect(units(ctx, key)).To(ConsistOf(
					channel.UnitUse{Channel: out.Key(), Unit: ignored},
				))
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

	Describe("Create", func() {
		It("Should refuse the units of a client", func(ctx SpecContext) {
			a := newArc(arc.TypeAutomation, arc.Base{
				Name:   "au_client",
				Source: arc.Source{Variant: arc.TextSource{}},
				Units:  []channel.UnitUse{{Channel: bar.Key()}},
			})
			Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) })).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("units: set by the Core")),
				))
		})
	})

	Describe("Import", func() {
		// imported returns the units of an automation that ignores the unit of ch,
		// after
		// an export, edit of the file, and an import.
		imported := func(
			ctx SpecContext, ch *channel.Channel, edit func(file string) string,
		) []channel.UnitUse {
			GinkgoHelper()
			a := newArc(arc.TypeAutomation, arc.Base{
				Name: ch.Name + "_program",
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: ch.Name + " > 50psi -> au_out",
				}}},
			})
			Expect(write(ctx, func(w arc.Writer) error {
				return w.Create(ctx, &a)
			})).To(Succeed())
			key := a.Base().Key
			used(ctx, key, ch.Key())
			label(ctx, ch, "K")
			adopt(ctx, first(*ch), nil)
			env := MustSucceed(svc.Export(ctx, db, arc.ResourceID(key)))
			file := edit(string(MustSucceed(json.Marshal(env))))
			GinkgoWriter.Println(file)
			Expect(json.Unmarshal([]byte(file), &env)).To(Succeed())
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
			return units(ctx, MustSucceed(uuid.Parse(id.Key)))
		}

		It("Should keep that a program ignores a unit", func(ctx SpecContext) {
			ch := late(ctx, "au_file_ignored")
			same := func(file string) string { return file }
			Expect(imported(ctx, &ch, same)).
				To(ConsistOf(channel.UnitUse{Channel: ch.Key(), Unit: ignored}))
		})

		It("Should drop the key of a unit of another Core", func(ctx SpecContext) {
			ch := late(ctx, "au_file_named")
			Expect(imported(ctx, &ch, func(file string) string {
				Expect(file).To(ContainSubstring(`"unit":65535`))
				return strings.ReplaceAll(file, `"unit":65535`, `"unit":3`)
			})).To(BeEmpty())
		})
	})
})
