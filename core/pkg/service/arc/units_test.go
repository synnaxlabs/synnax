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
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// arcWatcher depends on the Arc with its key, so a write of the Arc runs a hook.
type arcWatcher struct{ Arc arc.Key }

func (w arcWatcher) GorpKey() arc.Key { return w.Arc }

func (w arcWatcher) EncodeOrc(out *orc.Writer) error {
	out.Write(w.Arc[:])
	return nil
}

func (w *arcWatcher) DecodeOrc(in *orc.Reader) error {
	_, err := in.Read(w.Arc[:])
	return err
}

// failCommits makes the commit of each transaction fail that writes the Arc with key as
// one that match accepts, and sends to failed for each. It stops when the spec ends.
func failCommits(
	ctx context.Context,
	key arc.Key,
	match func(arc.Arc) bool,
	failed chan<- struct{},
) {
	GinkgoHelper()
	watchers := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[arc.Key, *arcWatcher]{
		DB:   db,
		Name: "arc_watcher",
		References: []gorp.Reference[arc.Key, *arcWatcher]{
			gorp.NewKeyReference(
				gorp.KeyReferenceConfig[arc.Key, *arcWatcher, arc.Key]{
					Name:     "arc",
					Table:    string(resource.TypeArc),
					OnDelete: gorp.Cascade,
					Kind:     gorp.Use,
					Targets:  func(w *arcWatcher) []arc.Key { return []arc.Key{w.Arc} },
				},
			),
		},
		OnTargetSet: map[string]func(context.Context, gorp.Tx, *arcWatcher) error{
			string(resource.TypeArc): func(
				ctx context.Context,
				tx gorp.Tx,
				w *arcWatcher,
			) error {
				var a arc.Arc
				if err := svc.NewRetrieve().
					Where(arc.MatchKeys(w.Arc)).
					Entry(&a).
					Exec(ctx, tx); err != nil || !match(a) {
					return err
				}
				gorp.BeforeCommit(tx, func(context.Context) error {
					failed <- struct{}{}
					return validate.ErrValidation
				})
				return nil
			},
		},
	}))
	Expect(watchers.NewCreate().Entry(&arcWatcher{Arc: key}).Exec(ctx, db)).
		To(Succeed())
}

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
	// breakArc adds a line that does not compile to the end of the Arc with key.
	breakArc := func(ctx context.Context, key arc.Key) {
		GinkgoHelper()
		doc := textOf(retrieveArc(ctx, key).Base()).Doc
		client := crdt.New(2)
		client.Load(doc.Inserts, doc.Deletes)
		end := len([]rune(textOf(retrieveArc(ctx, key).Base()).Materialize().Raw))
		ops := client.Insert(end, "au_missing -> au_out")
		edits := make([]arc.Action, 0, len(ops))
		for _, op := range ops {
			edits = append(edits, arc.NewInsertCharAction(arc.InsertCharPayload{
				ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
			}))
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, edits...)
		})).To(Succeed())
	}
	adopt := func(
		ctx context.Context,
		labels map[channel.Key]channel.UnitChange,
		keep func(gorp.Target) bool,
	) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(ctx, tx, labels, keep)
		})).To(Succeed())
	}
	retrieveChannel := func(ctx context.Context, name string) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	first := func(chs ...channel.Channel) map[channel.Key]channel.UnitChange {
		labels := make(map[channel.Key]channel.UnitChange, len(chs))
		for _, ch := range chs {
			labels[ch.Key()] = channel.UnitChange{New: ch.UnitText()}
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

	// move gives ch another unit, and tells no Arc.
	move := func(ctx context.Context, ch channel.Channel, unit string) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := channelSvc.NewWriter(tx).Apply(ctx, ch.Key(),
				channel.NewSetUnitAction(channel.SetUnitPayload{Unit: unit}))
			return err
		})).To(Succeed())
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

	Describe("ProgramUnits", func() {
		// moved creates a channel of t that was in psi before its new samples in bar.
		moved := func(ctx SpecContext, name string, t telem.DataType) channel.Channel {
			GinkgoHelper()
			chs := []channel.Channel{{
				Name:     name,
				Virtual:  true,
				DataType: t,
				Unit:     40_000,
				Units:    map[channel.UnitKey]string{0: "psi", 40_000: "bar"},
			}}
			createChannels(ctx, chs)
			return chs[0]
		}
		// with creates an Arc whose record names units.
		with := func(
			ctx SpecContext,
			t arc.Type,
			name, raw string,
			units ...channel.UnitUse,
		) arc.Key {
			GinkgoHelper()
			return createDeleted(ctx, newArc(t, arc.Base{
				Name:   name,
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
				Units:  units,
			})).Base().Key
		}
		psi := func(ch channel.Channel) channel.UnitUse {
			return channel.UnitUse{Channel: ch.Key(), Unit: 0}
		}

		It("Should name the unit of each channel of the program", func(
			ctx SpecContext,
		) {
			ch := moved(ctx, "au_moved", telem.Float64T)
			const raw = "au_moved > 50psi -> au_out"
			kept := with(ctx, arc.TypeAutomation, "au_kept", raw, psi(ch))
			follows := with(ctx, arc.TypeAutomation, "au_follows", raw)
			Expect(MustSucceed(svc.CompileProgram(ctx, kept)).ProgramUnits).
				To(ConsistOf(psi(ch), channel.UnitUse{Channel: out.Key()}))
			Expect(MustSucceed(svc.CompileProgram(ctx, follows)).ProgramUnits).
				To(ConsistOf(
					channel.UnitUse{Channel: ch.Key(), Unit: 40_000},
					channel.UnitUse{Channel: out.Key()},
				))
		})

		It("Should name the units of the channels that the nodes of a graph hold", func(
			ctx SpecContext,
		) {
			source := moved(ctx, "au_source", telem.Float64T)
			sink := moved(ctx, "au_sink", telem.Float64T)
			b := pipeBase("au_graph", source.Key(), sink.Key())
			b.Units = []channel.UnitUse{psi(source), psi(sink)}
			key := createDeleted(ctx, newAutomation(b)).Base().Key
			Expect(MustSucceed(svc.CompileProgram(ctx, key)).ProgramUnits).
				To(ConsistOf(psi(source), psi(sink)))
		})

		It("Should keep a graph from the unit that a channel moved to", func(
			ctx SpecContext,
		) {
			source := moved(ctx, "au_source", telem.Float64T)
			sink := moved(ctx, "au_sink", telem.Float64T)
			b := pipeBase("au_graph", source.Key(), sink.Key())
			b.Units = []channel.UnitUse{
				{Channel: source.Key(), Unit: ignored},
				{Channel: sink.Key(), Unit: ignored},
			}
			key := createDeleted(ctx, newAutomation(b)).Base().Key
			Expect(dispatch(ctx, key, "au", []arc.Action{
				arc.NewSetNodeInputsAction(arc.SetNodeInputsPayload{
					Key:    "sink",
					Inputs: msgpack.EncodedJSON{"channel": float64(sink.Key())},
				}),
			})).To(Succeed())
			Consistently(func() []channel.UnitUse { return units(ctx, key) }).
				Should(ConsistOf(b.Units))
		})

		It("Should name the channels that only a module reads", func(ctx SpecContext) {
			ch := moved(ctx, "au_moved", telem.Float64T)
			with(ctx, arc.TypeModule, "au_module",
				"export func hot() bool { return au_moved > 50psi }", psi(ch))
			key := with(ctx, arc.TypeAutomation, "au_importer",
				"import time\nimport au_module\n\n"+
					"time.interval(1s) -> au_module.hot() -> au_out")
			Expect(MustSucceed(svc.CompileProgram(ctx, key)).ProgramUnits).
				To(ContainElement(psi(ch)))
		})

		It("Should read whole numbers in another unit as float64", func(
			ctx SpecContext,
		) {
			ch := moved(ctx, "au_counts", telem.Int16T)
			const raw = "au_counts > 50.5psi -> au_out"
			key := with(ctx, arc.TypeAutomation, "au_fraction", raw, psi(ch))
			MustSucceed(svc.CompileProgram(ctx, key))
		})

		It("Should keep ignoring the unit of a channel that has a later one", func(
			ctx SpecContext,
		) {
			ch := moved(ctx, "au_moved", telem.Float64T)
			use := channel.UnitUse{Channel: ch.Key(), Unit: ignored}
			key := with(
				ctx, arc.TypeAutomation, "au_ignores", "au_moved -> au_plain", use,
			)
			used(ctx, key, ch.Key())
			Expect(units(ctx, key)).To(ConsistOf(use))
			Expect(MustSucceed(svc.CompileProgram(ctx, key)).ProgramUnits).
				To(ContainElement(psi(ch)))
		})

		It("Should refuse a module that reads a channel in another unit", func(
			ctx SpecContext,
		) {
			ch := moved(ctx, "au_moved", telem.Float64T)
			with(ctx, arc.TypeModule, "au_module",
				"export func hot() bool { return au_moved > 50 }", psi(ch))
			key := with(ctx, arc.TypeAutomation, "au_importer",
				"import au_module\n\nau_moved -> au_module.hot() -> au_out")
			Expect(svc.CompileProgram(ctx, key)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channel \"au_moved\" is in bar in the automation, but in psi in "+
						"the module \"au_module\"",
				)),
			))
		})

		DescribeTable("Should compile what reads each channel in one unit",
			func(ctx SpecContext, inner, outer, raw string) {
				ch := moved(ctx, "au_moved", telem.Float64T)
				with(ctx, arc.TypeModule, "au_inner", inner, psi(ch))
				with(ctx, arc.TypeModule, "au_outer", outer)
				key := with(ctx, arc.TypeAutomation, "au_importer", raw)
				MustSucceed(svc.CompileProgram(ctx, key))
			},
			Entry("beside a module that only gives the channel a name",
				"export limit := au_moved",
				"export func hot() bool { return au_moved > 50 }",
				"import au_inner\nimport au_outer\n\n"+
					"au_inner.limit -> au_outer.hot() -> au_out"),
			Entry(
				"through a module that calls the one that reads it",
				"export func hot() bool { return au_moved > 50 }",
				"import au_inner\n\nexport func hotter() bool { return au_inner.hot() }",
				"import time\nimport au_outer\n\n"+
					"time.interval(1s) -> au_outer.hotter() -> au_out",
			),
		)

		It("Should take two entries with the same unit as one", func(ctx SpecContext) {
			chs := []channel.Channel{{
				Name:     "au_twice",
				Virtual:  true,
				DataType: telem.Float64T,
				Unit:     1,
				Units:    map[channel.UnitKey]string{0: "psi", 1: "psi"},
			}}
			createChannels(ctx, chs)
			with(ctx, arc.TypeModule, "au_module",
				"export func hot() bool { return au_twice > 50 }", psi(chs[0]))
			key := with(ctx, arc.TypeAutomation, "au_importer",
				"import au_module\n\nau_twice -> au_module.hot() -> au_out")
			MustSucceed(svc.CompileProgram(ctx, key))
		})

		DescribeTable("Should ask for a deploy when the program takes a later unit",
			func(ctx SpecContext, asks bool, units ...channel.UnitKey) {
				ch := moved(ctx, "au_hashed", telem.Float64T)
				uses := make([]channel.UnitUse, 0, len(units))
				for _, unit := range units {
					uses = append(uses, channel.UnitUse{Channel: ch.Key(), Unit: unit})
				}
				key := with(
					ctx, arc.TypeAutomation, "au_task", "au_hashed > 50 -> au_out",
					uses...,
				)
				var tsk *task.Task
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					tsk, err = svc.NewWriter(tx).UpdateTask(
						ctx, key, arc.TaskUpdate{Rack: new(testRack.Key)},
					)
					return err
				})).To(Succeed())
				program := *MustSucceed(svc.CompileProgram(ctx, key)).Program
				same := Equal(MustSucceed(arc.HashProgram(program)))
				if asks {
					same = Not(same)
				}
				Expect(tsk.Config["hash"]).To(same)
			},
			Entry("in the first unit", false, channel.UnitKey(0)),
			Entry("when it ignores the unit", false, ignored),
			Entry("in the unit of new samples", true),
		)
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
				return svc.ChangeUnits(ctx, tx, first(ch), nil)
			})).To(Succeed())
			Expect(wasm("au_importer_bar", imported+"50bar -> au_out")).
				To(Equal(wasm("au_own_bar", "au_named > 50bar -> au_out")))
			Expect(wasm("au_importer_psi", imported+"50psi -> au_out")).
				To(Equal(wasm("au_own_psi", "au_named > 50psi -> au_out")))
		})

	Describe("ChangeUnits for a move", func() {
		keep := func(ctx context.Context, ch channel.Channel) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					ch.Key(): {
						Moved: true,
						Old:   ch.Units[channel.UnlabeledUnit],
						New:   "kPa",
					},
				}, nil)
			})).To(Succeed())
		}

		It("Should keep the program of an automation when a channel gets another unit",
			func(ctx SpecContext) {
				key := create(
					ctx, arc.TypeAutomation, "au_kept", "au_bar > 50psi -> au_out",
				)
				used(ctx, key, bar.Key())
				before := MustSucceed(svc.CompileProgram(ctx, key))
				move(ctx, bar, "kPa")
				keep(ctx, bar)
				Expect(units(ctx, key)).To(ConsistOf(
					channel.UnitUse{Channel: bar.Key(), Unit: 0},
				))
				after := MustSucceed(svc.CompileProgram(ctx, key))
				Expect(after.Program.WASM).To(Equal(before.Program.WASM))
			})

		It("Should keep the unit of a module, and the program that uses it", func(
			ctx SpecContext,
		) {
			module := create(ctx, arc.TypeModule, "au_module",
				"export func hot() bool { return au_bar > 50 }")
			used(ctx, module, bar.Key())
			key := create(ctx, arc.TypeAutomation, "au_importer",
				"import time\nimport au_module\n\n"+
					"time.interval(1s) -> au_module.hot() -> au_out")
			before := MustSucceed(svc.CompileProgram(ctx, key))
			move(ctx, bar, "kPa")
			keep(ctx, bar)
			Expect(units(ctx, module)).To(ConsistOf(
				channel.UnitUse{Channel: bar.Key(), Unit: 0},
			))
			after := MustSucceed(svc.CompileProgram(ctx, key))
			Expect(after.Program.WASM).To(Equal(before.Program.WASM))
			Expect(after.ProgramUnits).To(ContainElement(
				channel.UnitUse{Channel: bar.Key(), Unit: 0},
			))
		})

		It("Should keep the units of a graph", func(ctx SpecContext) {
			graph := createDeleted(ctx, newAutomation(
				pipeBase("au_graph", bar.Key(), plain.Key()),
			)).Base().Key
			before := MustSucceed(svc.CompileProgram(ctx, graph))
			move(ctx, bar, "kPa")
			keep(ctx, bar)
			Expect(units(ctx, graph)).To(ConsistOf(
				channel.UnitUse{Channel: bar.Key(), Unit: 0},
			))
			after := MustSucceed(svc.CompileProgram(ctx, graph))
			Expect(after.Program.WASM).To(Equal(before.Program.WASM))
			Expect(after.ProgramUnits).To(ContainElement(
				channel.UnitUse{Channel: bar.Key(), Unit: 0},
			))
		})

		It("Should follow the unit of a channel once a person asks", func(
			ctx SpecContext,
		) {
			key := create(
				ctx, arc.TypeAutomation, "au_follows", "au_bar > 50bar -> au_out",
			)
			used(ctx, key, bar.Key())
			move(ctx, bar, "kPa")
			keep(ctx, bar)
			kept := MustSucceed(svc.CompileProgram(ctx, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(ctx, key, arc.NewFollowUnitAction(
					arc.FollowUnitPayload{Channel: bar.Key()},
				))
			})).To(Succeed())
			Expect(units(ctx, key)).To(BeEmpty())
			follows := MustSucceed(svc.CompileProgram(ctx, key))
			Expect(follows.Program.WASM).ToNot(Equal(kept.Program.WASM))
		})

		It("Should keep the unit of a channel that an automation writes", func(
			ctx SpecContext,
		) {
			key := create(
				ctx, arc.TypeAutomation, "au_writes", "au_plain -> au_kelvin",
			)
			used(ctx, key, plain.Key())
			kelvin := retrieveChannel(ctx, "au_kelvin")
			keep(ctx, kelvin)
			Expect(units(ctx, key)).To(ConsistOf(
				channel.UnitUse{Channel: kelvin.Key(), Unit: 0},
			))
		})

		It("Should leave an automation that keep accepts", func(ctx SpecContext) {
			key := create(
				ctx, arc.TypeAutomation, "au_left", "au_bar > 50psi -> au_out",
			)
			used(ctx, key, bar.Key())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
				}, func(holder gorp.Target) bool {
					return holder == gorp.NewTarget(string(resource.TypeArc), key)
				})
			})).To(Succeed())
			Expect(units(ctx, key)).To(BeEmpty())
		})

		It("Should keep the unit that an automation already names", func(
			ctx SpecContext,
		) {
			ch := late(ctx, "au_named")
			key := create(
				ctx, arc.TypeAutomation, "au_names", "au_named > 50 -> au_out",
			)
			used(ctx, key, ch.Key())
			label(ctx, &ch, "psi")
			adopt(ctx, first(ch), nil)
			keep(ctx, ch)
			Expect(units(ctx, key)).To(ConsistOf(
				channel.UnitUse{Channel: ch.Key(), Unit: ignored},
			))
		})

		It("Should change nothing for an Arc that does not use the channel", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "au_other", "au_bar > 50 -> au_out")
			used(ctx, key, bar.Key())
			keep(ctx, plain)
			Expect(units(ctx, key)).To(BeEmpty())
		})
	})

	Describe("ChangeUnits for a first unit", func() {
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
					Expect(svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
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
			func(ctx SpecContext, label channel.UnitChange) {
				adopt(ctx, map[channel.Key]channel.UnitChange{bar.Key(): label}, nil)
				Expect(units(ctx, key)).To(BeEmpty())
			},
			Entry("a corrected one", channel.UnitChange{Old: "psi", New: "bar"}),
			Entry("a removed one", channel.UnitChange{Old: "psi"}),
		)

		It("Should change nothing for a channel that no Arc uses", func(
			ctx SpecContext,
		) {
			adopt(ctx, map[channel.Key]channel.UnitChange{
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

	Describe("An Arc that is not synced", func() {
		// edit replaces the text of the Arc with key. The unit then changes before the
		// resync of the edit, which waits for the debounce.
		edit := func(ctx context.Context, key arc.Key, raw string) {
			GinkgoHelper()
			replaceText(ctx, retrieveArc(ctx, key).Base(), 902, "au", raw)
		}
		// moved gives au_bar the unit kPa and keeps the units of the Arcs.
		moved := func(ctx context.Context) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := channelSvc.NewWriter(tx).Apply(ctx, bar.Key(),
					channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "kPa"}),
				); err != nil {
					return err
				}
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
				}, nil)
			})).To(Succeed())
		}
		// labeled gives au_plain its first unit, psi, and tells the Arcs.
		labeled := func(ctx context.Context) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := channelSvc.NewWriter(tx).Apply(ctx, plain.Key(),
					channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: "psi"}),
				); err != nil {
					return err
				}
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					plain.Key(): {New: "psi"},
				}, nil)
			})).To(Succeed())
		}
		kept := func() channel.UnitUse { return channel.UnitUse{Channel: bar.Key()} }
		ignores := func() channel.UnitUse {
			return channel.UnitUse{Channel: plain.Key(), Unit: ignored}
		}

		It("Should keep the unit of a channel that an edit of a module reads", func(
			ctx SpecContext,
		) {
			module := create(ctx, arc.TypeModule, "au_module",
				"export func hot() bool { return au_plain > 50 }")
			used(ctx, module, plain.Key())
			key := create(ctx, arc.TypeAutomation, "au_importer",
				"import time\nimport au_module\n\n"+
					"time.interval(1s) -> au_module.hot() -> au_out")
			used(ctx, key, plain.Key())
			edit(ctx, module, "export func hot() bool { return au_bar > 50psi }")
			moved(ctx)
			Expect(units(ctx, module)).To(ConsistOf(kept()))
			program := MustSucceed(svc.CompileProgram(ctx, key))
			Expect(program.ProgramUnits).To(ContainElement(kept()))
			By("Keeping it after the resync")
			used(ctx, module, bar.Key())
			Expect(units(ctx, module)).To(ConsistOf(kept()))
		})

		It("Should ignore the first unit of a channel that an edit reads", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "au_edit", "au_bar > 50 -> au_out")
			used(ctx, key, bar.Key())
			edit(ctx, key, "au_bar > 50 or au_plain > 50bar -> au_out")
			labeled(ctx)
			Expect(units(ctx, key)).To(ConsistOf(ignores()))
			used(ctx, key, bar.Key(), plain.Key())
			Expect(units(ctx, key)).To(ConsistOf(ignores()))
		})

		It("Should keep the unit for an Arc of the same transaction", func(
			ctx SpecContext,
		) {
			a := newAutomation(arc.Base{
				Name: "au_same_tx",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "au_bar > 50 -> au_out"},
				}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &a); err != nil {
					return err
				}
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
				}, nil)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Delete(ctx, a.Base().Key)
				})).To(Succeed())
			})
			Expect(units(ctx, a.Base().Key)).To(ConsistOf(kept()))
		})

		DescribeTable(
			"Should keep and ignore the units of a text that does not compile",
			func(ctx SpecContext, t arc.Type, raw string) {
				key := create(ctx, t, "au_broken", raw)
				// The resync of an older Arc normally ends before the one of a later
				// Arc.
				used(
					ctx,
					create(ctx, arc.TypeAutomation, "au_after", "au_bar -> au_plain"),
					bar.Key(),
				)
				Expect(retrieveArc(ctx, key).Base().Reads).To(BeEmpty())
				moved(ctx)
				labeled(ctx)
				Expect(units(ctx, key)).To(ConsistOf(kept(), ignores()))
			},
			Entry("with a wrong type", arc.TypeAutomation,
				"au_bar > 50 or au_plain > \"a\" -> au_out"),
			Entry("with a syntax error", arc.TypeAutomation,
				"au_bar > 50 or au_plain > "),
			Entry("with an unknown name", arc.TypeAutomation,
				"au_bar > 50 or au_plain > au_missing -> au_out"),
			Entry("with an unknown module", arc.TypeModule,
				"import au_missing\nexport func hot() bool {\n"+
					"\treturn au_bar > 50 or au_plain > au_missing.limit()\n}"),
		)

		It("Should keep the unit of a channel that the function of a graph reads", func(
			ctx SpecContext,
		) {
			b := pipeBase("au_graph", plain.Key(), plain.Key())
			src, ok := b.Source.Variant.(arc.GraphSource)
			Expect(ok).To(BeTrue())
			src.Graph.Functions = ir.Functions{{
				Key:  "hot",
				Body: ir.Body{Raw: "{ x := au_bar > 50psi }"},
			}}
			b.Source.Variant = src
			key := createDeleted(ctx, newAutomation(b)).Base().Key
			moved(ctx)
			Expect(units(ctx, key)).To(ConsistOf(kept()))
		})

		It("Should keep the unit of a channel that a module gives a name", func(
			ctx SpecContext,
		) {
			inner := create(ctx, arc.TypeModule, "au_inner", "export limit := au_bar")
			used(ctx, inner, bar.Key())
			outer := create(ctx, arc.TypeModule, "au_outer",
				"import au_inner\n\nexport top := au_inner.limit")
			used(ctx, outer, bar.Key())
			key := create(ctx, arc.TypeAutomation, "au_reads_name",
				"au_plain > 50 -> au_out")
			used(ctx, key, plain.Key())
			edit(ctx, key, "import au_outer\n\nau_outer.top > 50 -> au_out")
			moved(ctx)
			Expect(units(ctx, key)).To(ConsistOf(kept()))
		})

		It("Should give an importer the channels of its own modules only", func(
			ctx SpecContext,
		) {
			a := create(ctx, arc.TypeModule, "au_mod_a", "export limit := au_bar")
			b := create(ctx, arc.TypeModule, "au_mod_b", "export limit := au_bar")
			used(ctx, a, bar.Key())
			used(ctx, b, bar.Key())
			key := create(ctx, arc.TypeAutomation, "au_reads_a",
				"import au_mod_a\n\nau_mod_a.limit > 50 -> au_out")
			used(ctx, key, bar.Key())
			other := late(ctx, "au_first")
			edit(ctx, a, "export limit := au_plain")
			edit(ctx, b, "export limit := au_first")
			label(ctx, &other, "psi")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					plain.Key(): {New: "psi"}, other.Key(): {New: "psi"},
				}, nil)
			})).To(Succeed())
			Expect(units(ctx, key)).To(ConsistOf(ignores()))
		})

		// shadows creates a module with a variable that has the name of au_bar. Its
		// source names the channel, and its lists do not hold it.
		shadows := func(ctx SpecContext) arc.Key {
			GinkgoHelper()
			key := create(ctx, arc.TypeModule, "au_shadow",
				"export func hot() bool {\n\tau_bar := 5.0\n"+
					"\treturn au_plain > au_bar\n}")
			used(ctx, key, plain.Key())
			return key
		}

		It("Should trust the lists again after an edit that rolls back", func(
			ctx SpecContext,
		) {
			key := shadows(ctx)
			doc := crdt.New(903)
			stored := textOf(retrieveArc(ctx, key).Base()).Doc
			doc.Load(stored.Inserts, stored.Deletes)
			Expect(write(ctx, func(w arc.Writer) error {
				for range 2 {
					op := doc.Insert(0, " ")[0]
					if err := w.Apply(ctx, key,
						arc.NewInsertCharAction(arc.InsertCharPayload{
							ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
						}),
					); err != nil {
						return err
					}
				}
				return validate.ErrValidation
			})).To(MatchError(validate.ErrValidation))
			moved(ctx)
			Expect(units(ctx, key)).To(BeEmpty())
		})

		It("Should trust the lists after a write of a channel that they hold", func(
			ctx SpecContext,
		) {
			key := shadows(ctx)
			ch := plain
			label(ctx, &ch, "psi")
			moved(ctx)
			Expect(units(ctx, key)).To(BeEmpty())
		})

		DescribeTable(
			"Should follow the imports of a text that does not parse",
			func(ctx SpecContext, raw string) {
				module := create(ctx, arc.TypeModule, "au_limits",
					"export limit := au_bar")
				used(ctx, module, bar.Key())
				key := create(ctx, arc.TypeAutomation, "au_unparsed", raw)
				moved(ctx)
				Expect(units(ctx, key)).To(ConsistOf(kept()))
			},
			Entry("one import", "import au_limits\n\nau_limits.limit > "),
			Entry("an alias", "import au_limits as l\n\nl.limit > "),
			Entry("a block", "import (\n\ttime\n\tau_limits as l\n)\n\nl.limit > "),
			Entry(
				"a path with no head",
				"import (.time au_limits)\n\nau_limits.limit > ",
			),
		)

		It(
			"Should keep the unit for the importer when a module renames a channel",
			func(
				ctx SpecContext,
			) {
				module := create(
					ctx,
					arc.TypeModule,
					"au_names",
					"export limit := au_plain",
				)
				used(ctx, module, plain.Key())
				key := create(ctx, arc.TypeAutomation, "au_reads_name",
					"import au_names\n\nau_names.limit > 50 -> au_out")
				used(ctx, key, plain.Key())
				edit(ctx, module, "export limit := au_bar")
				moved(ctx)
				Expect(units(ctx, key)).To(ConsistOf(kept()))
				Expect(MustSucceed(svc.CompileProgram(ctx, key)).ProgramUnits).
					To(ContainElement(kept()))
			},
		)

		It("Should drop the unit once the text compiles without the channel", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "au_fixed",
				"au_bar > 50 or au_plain > ")
			moved(ctx)
			Expect(units(ctx, key)).To(ConsistOf(kept()))
			edit(ctx, key, "au_plain > 50 -> au_out")
			used(ctx, key, plain.Key())
			Expect(units(ctx, key)).To(BeEmpty())
		})

		It("Should change nothing for a text that does not name the channel", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "au_other",
				"au_plain > 50 -> au_out // au_bar")
			moved(ctx)
			Expect(units(ctx, key)).To(BeEmpty())
		})

		It(
			"Should ignore the units of a listed channel and of one that an edit adds",
			func(
				ctx SpecContext,
			) {
				key := create(
					ctx,
					arc.TypeAutomation,
					"au_both",
					"au_plain > 50 -> au_out",
				)
				used(ctx, key, plain.Key())
				other := late(ctx, "au_first")
				edit(ctx, key, "au_plain > 50bar or au_first > 50bar -> au_out")
				label(ctx, &plain, "psi")
				label(ctx, &other, "psi")
				adopt(ctx, first(plain, other), nil)
				Expect(units(ctx, key)).To(ConsistOf(
					ignores(), channel.UnitUse{Channel: other.Key(), Unit: ignored},
				))
			},
		)

		It("Should read modules that import each other once", func(ctx SpecContext) {
			a := create(ctx, arc.TypeModule, "au_ring_a",
				"import au_ring_b\n\nexport limit := au_bar")
			b := create(ctx, arc.TypeModule, "au_ring_b",
				"import au_ring_a\n\nexport top := au_ring_a.limit")
			moved(ctx)
			Expect(units(ctx, a)).To(ConsistOf(kept()))
			Expect(units(ctx, b)).To(ConsistOf(kept()))
		})

		It(
			"Should keep the unit of a channel in a module that two modules import",
			func(
				ctx SpecContext,
			) {
				create(ctx, arc.TypeModule, "au_base", "export limit := au_bar")
				create(ctx, arc.TypeModule, "au_left",
					"import au_base\n\nexport top := au_base.limit")
				create(ctx, arc.TypeModule, "au_right",
					"import au_base\n\nexport top := au_base.limit")
				key := create(ctx, arc.TypeAutomation, "au_diamond",
					"import au_left\nimport au_right\n\n"+
						"au_left.top > 50 or au_right.top > ")
				moved(ctx)
				Expect(units(ctx, key)).To(ConsistOf(kept()))
			},
		)

		It("Should keep the unit after the lists move to another channel", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "au_healed", "au_bar > 50 -> au_out")
			used(ctx, key, bar.Key())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := channelSvc.NewWriter(tx).Retarget(
					ctx,
					map[channel.Key]channel.Key{bar.Key(): plain.Key()},
					func(id gorp.ReferenceID) bool {
						return id == gorp.ReferenceID{
							Table: string(resource.TypeArc), Name: "reads",
						}
					},
				); err != nil {
					return err
				}
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
				}, nil)
			})).To(Succeed())
			Expect(units(ctx, key)).To(ConsistOf(kept()))
		})

		It("Should keep the unit for an Arc restored before its delete returns", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "au_back", "au_bar > 50 -> au_out")
			used(ctx, key, bar.Key())
			restored := retrieveArc(ctx, key)
			b := restored.Base()
			b.Reads, b.Writes = nil, nil
			restored.SetBase(b)
			var restore gorp.Tx
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				// The hook runs after the delete commits and before the Service
				// follows the commit.
				gorp.AfterEnd(tx, func(bool) {
					restore = db.OpenTx()
					Expect(svc.NewWriter(restore).Create(ctx, &restored)).To(Succeed())
				})
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
			DeferClose(restore)
			Expect(svc.ChangeUnits(ctx, restore, map[channel.Key]channel.UnitChange{
				bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
			}, nil)).To(Succeed())
			Expect(restore.Commit(ctx)).To(Succeed())
			Expect(units(ctx, key)).To(ConsistOf(kept()))
		})

		It("Should keep the unit after the commit of a resync fails", func(
			ctx SpecContext,
		) {
			key := create(
				ctx,
				arc.TypeAutomation,
				"au_failed",
				"au_plain > 50 -> au_out",
			)
			used(ctx, key, plain.Key())
			failed := make(chan struct{}, 10)
			failCommits(ctx, key, func(a arc.Arc) bool {
				return slices.Contains(a.Base().Reads, bar.Key())
			}, failed)
			edit(ctx, key, "au_bar > 50 -> au_out")
			Eventually(failed).Should(Receive())
			// The resync holds the Arc again just after its transaction ends.
			Eventually(func(g Gomega) {
				var kept []channel.UnitUse
				g.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.ChangeUnits(
						ctx,
						tx,
						map[channel.Key]channel.UnitChange{
							bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
						},
						nil,
					); err != nil {
						return err
					}
					var a arc.Arc
					if err := svc.NewRetrieve().
						Where(arc.MatchKeys(key)).
						Entry(&a).
						Exec(ctx, tx); err != nil {
						return err
					}
					kept = a.Base().Units
					return validate.ErrValidation
				})).To(MatchError(validate.ErrValidation))
				g.Expect(kept).To(ConsistOf(channel.UnitUse{Channel: bar.Key()}))
			}).Should(Succeed())
			Expect(retrieveArc(ctx, key).Base().Reads).To(ConsistOf(plain.Key()))
		})

		It(
			"Should keep the unit for an Arc restored after a delete in its resync",
			func(
				ctx SpecContext,
			) {
				var (
					target  arc.Key
					deleted = make(chan struct{})
					once    sync.Once
				)
				openService(
					ctx,
					compileThen(func(ctx context.Context, a arc.AutomationArc) {
						if a.Name != "au_gone" {
							return
						}
						once.Do(func() {
							defer GinkgoRecover()
							defer close(deleted)
							target = a.Key
							Expect(write(ctx, func(w arc.Writer) error {
								return w.Delete(ctx, a.Key)
							})).To(Succeed())
						})
					}),
				)
				key := create(
					ctx,
					arc.TypeAutomation,
					"au_gone",
					"au_bar > 50 -> au_out",
				)
				Eventually(deleted).Should(BeClosed())
				Expect(target).To(Equal(key))
				By("Waiting for a resync that began later")
				used(
					ctx,
					create(
						ctx,
						arc.TypeAutomation,
						"au_after",
						"au_plain > 50 -> au_out",
					),
					plain.Key(),
				)
				Expect(MustSucceed(svc.NewRetrieve().
					Where(arc.MatchKeys(key)).
					Exists(ctx, db))).To(BeFalse())
				a := newAutomation(arc.Base{
					Key:  key,
					Name: "au_gone_back",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: "au_bar > 50 -> au_out"},
					}},
				})
				Expect(
					write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) }),
				).
					To(Succeed())
				moved(ctx)
				Expect(units(ctx, key)).To(ConsistOf(kept()))
			},
		)

		It("Should leave the Arc when keep accepts it", func(ctx SpecContext) {
			key := create(ctx, arc.TypeAutomation, "au_left", "au_bar > 50 -> au_out")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
				}, func(holder gorp.Target) bool { return holder == arcTarget(key) })
			})).To(Succeed())
			Expect(units(ctx, key)).To(BeEmpty())
		})
	})

	Describe("Resync", func() {
		// settled creates an Arc that reads a channel, makes it ignore the first unit
		// of the channel, psi, and returns its entries after a resync that began later:
		// the one that stores the read of au_plain, which the edit adds.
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
			Entry("beside a call in a module", arc.TypeModule,
				"import math\nexport func hot() bool { "+
					"return math.abs(au_first) > 50bar }"),
			Entry("in a value that a module exports", arc.TypeModule,
				"export gain := au_first * 2.0"),
			Entry("in a struct that a module exports", arc.TypeModule,
				"export struct tank { pt chan f64, }\n"+
					"export ox := tank{pt = au_first}"),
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

	Describe("Files", func() {
		export := func(ctx context.Context, key arc.Key) imex.Envelope {
			GinkgoHelper()
			return WireRoundTrip(
				MustSucceed(svc.Export(ctx, db, arc.ResourceID(key))),
			)
		}
		fileUnits := func(ctx context.Context, key arc.Key) []channelversions.FileUnit {
			GinkgoHelper()
			return MustSucceed(versions.DecodeUnits(export(ctx, key)))
		}
		importFile := func(ctx context.Context, env imex.Envelope) (arc.Key, error) {
			var id resource.ID
			if err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, env, imex.ImportOptions{
					Parent: testParent,
				})
				return err
			}); err != nil {
				return arc.Key{}, err
			}
			key, err := uuid.Parse(id.Key)
			if err != nil {
				return arc.Key{}, err
			}
			DeferCleanup(func(ctx SpecContext) {
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Delete(ctx, key)
				})).To(Succeed())
			})
			return key, nil
		}
		// file returns the file of an Arc with the text raw and, as JSON, its units.
		file := func(t arc.Type, raw, units string) imex.Envelope {
			GinkgoHelper()
			var env imex.Envelope
			Expect(json.Unmarshal(fmt.Appendf(nil, `{
				"version": %d, "type": "arc-%s", "name": "au_file_program",
				"source": {"mode": "text", "text": {"raw": %q}}, "units": %s
			}`, versions.Latest, t, raw, units), &env)).To(Succeed())
			return env
		}
		// oldFile returns file as v0.62.2 wrote it, with no units.
		oldFile := func(t arc.Type, raw string) imex.Envelope {
			GinkgoHelper()
			typ := "arc"
			if t == arc.TypeModule {
				typ = "arc-module"
			}
			var env imex.Envelope
			Expect(json.Unmarshal(fmt.Appendf(nil, `{
				"version": 4, "type": %q, "name": "au_file_program",
				"key": "11111111-2222-3333-4444-555555555555",
				"source": {"mode": "text", "text": {"raw": %q}}
			}`, typ, raw), &env)).To(Succeed())
			return env
		}

		It("Should name the unit of each channel of numbers", func(ctx SpecContext) {
			ch := late(ctx, "au_file")
			key := create(
				ctx,
				arc.TypeAutomation,
				"au_file_program",
				"au_bar > 50psi -> au_out\nau_file > 2 -> au_out\nau_plain -> au_kelvin",
			)
			used(ctx, key, bar.Key(), ch.Key(), plain.Key())
			kelvin := retrieveChannel(ctx, "au_kelvin")
			Expect(fileUnits(ctx, key)).To(ConsistOf(
				channelversions.FileUnit{Channel: bar.Key(), Unit: "bar"},
				channelversions.FileUnit{Channel: kelvin.Key(), Unit: "K"},
				channelversions.FileUnit{Channel: plain.Key()},
				channelversions.FileUnit{Channel: ch.Key()},
			))
			By("Naming a unit that the program is older than as no text")
			label(ctx, &ch, "psi")
			adopt(ctx, first(ch), nil)
			Expect(fileUnits(ctx, key)).
				To(ContainElement(channelversions.FileUnit{Channel: ch.Key()}))
		})

		It("Should name the unit that the program keeps", func(ctx SpecContext) {
			key := create(
				ctx, arc.TypeAutomation, "au_file_program", "au_bar > 50 -> au_out",
			)
			used(ctx, key, bar.Key())
			move(ctx, bar, "kPa")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					bar.Key(): {Moved: true, Old: "bar", New: "kPa"},
				}, nil)
			})).To(Succeed())
			Expect(fileUnits(ctx, key)).
				To(ConsistOf(channelversions.FileUnit{Channel: bar.Key(), Unit: "bar"}))
		})

		It("Should compile a file from before a channel got another unit the same way",
			func(ctx SpecContext) {
				key := create(
					ctx, arc.TypeAutomation, "au_file_program", "au_bar > 50 -> au_out",
				)
				used(ctx, key, bar.Key())
				before := MustSucceed(svc.CompileProgram(ctx, key))
				env := export(ctx, key)
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Delete(ctx, key)
				})).To(Succeed())
				move(ctx, bar, "kPa")
				imported := MustSucceed(importFile(ctx, env))
				Expect(units(ctx, imported)).
					To(ConsistOf(channel.UnitUse{Channel: bar.Key(), Unit: 0}))
				after := MustSucceed(svc.CompileProgram(ctx, imported))
				Expect(after.Program.WASM).To(Equal(before.Program.WASM))
				Expect(after.ProgramUnits).To(Equal(before.ProgramUnits))
			})

		It(
			"Should compile a file from before a channel got its first unit the same way",
			func(ctx SpecContext) {
				ch := late(ctx, "au_file")
				key := create(
					ctx,
					arc.TypeAutomation,
					"au_file_program",
					"au_file > 50psi -> au_out",
				)
				used(ctx, key, ch.Key())
				before := MustSucceed(svc.CompileProgram(ctx, key))
				env := export(ctx, key)
				Expect(write(ctx, func(w arc.Writer) error {
					return w.Delete(ctx, key)
				})).To(Succeed())
				label(ctx, &ch, "bar")
				imported := MustSucceed(importFile(ctx, env))
				Expect(units(ctx, imported)).
					To(ConsistOf(channel.UnitUse{Channel: ch.Key(), Unit: ignored}))
				after := MustSucceed(svc.CompileProgram(ctx, imported))
				Expect(after.Program.WASM).To(Equal(before.Program.WASM))
			},
		)

		DescribeTable("Should read the unit of a file",
			func(ctx SpecContext, had []string, unit, expected string) {
				ch := late(ctx, "au_file")
				for i, text := range had {
					if i == 0 {
						label(ctx, &ch, text)
					} else {
						move(ctx, ch, text)
					}
				}
				named := fmt.Sprintf(`[{"channel": %d, "unit": %q}]`, ch.Key(), unit)
				if unit == "none" {
					named = "[]"
				}
				key := MustSucceed(importFile(ctx, file(
					arc.TypeAutomation, "au_file > 50 -> au_out", named,
				)))
				ch = retrieveChannel(ctx, "au_file")
				texts := lo.Map(units(ctx, key), func(u channel.UnitUse, _ int) string {
					Expect(u.Channel).To(Equal(ch.Key()))
					if u.Unit == ignored {
						return "ignored"
					}
					return ch.Units[u.Unit]
				})
				if expected == "" {
					Expect(texts).To(BeEmpty())
				} else {
					Expect(texts).To(ConsistOf(expected))
				}
				if len(had) > 0 {
					Expect(ch.UnitText()).To(Equal(had[len(had)-1]))
				} else {
					Expect(ch.Units).To(BeEmpty())
				}
			},
			Entry("that the channel has now", []string{"psi", "bar"}, "bar", ""),
			Entry("that the channel had", []string{"psi", "bar"}, "psi", "psi"),
			Entry("that the channel never had", []string{"psi"}, "kPa", "kPa"),
			Entry("of a channel that has none here", nil, "psi", ""),
			Entry("that the program is older than",
				[]string{"psi", "bar"}, "", "ignored"),
			Entry("with no text for a channel that has no unit here", nil, "", ""),
			Entry("with no line for a channel that moved",
				[]string{"psi", "bar", "kPa"}, "none", ""),
			Entry("with no line for a channel that did not move",
				[]string{"psi"}, "none", ""),
		)

		DescribeTable("Should keep the numbers of an older file",
			func(ctx SpecContext, t arc.Type, raw string) {
				create(ctx, arc.TypeModule, "au_names", "export limit := au_bar")
				move(ctx, bar, "K")
				key := MustSucceed(importFile(ctx, oldFile(t, raw)))
				Expect(units(ctx, key)).
					To(ConsistOf(channel.UnitUse{Channel: bar.Key(), Unit: ignored}))
			},
			Entry("of a module",
				arc.TypeModule, "export func over() bool { return au_bar > 50 }"),
			Entry("whose program does not compile in the unit of now",
				arc.TypeAutomation, "au_bar > 50psi -> au_out"),
			Entry("whose program does not compile",
				arc.TypeAutomation, "au_bar > 50 -> au_out\nau_bar -> au_nowhere"),
			Entry("whose program gets the channel from a module",
				arc.TypeAutomation, "import au_names\n\nau_names.limit > 50 -> au_out"),
			Entry("whose program writes the channel",
				arc.TypeAutomation, "au_plain -> au_bar"),
		)

		It("Should keep the numbers of an older file of a channel that did not move",
			func(ctx SpecContext) {
				key := MustSucceed(importFile(ctx, oldFile(
					arc.TypeAutomation, "au_bar > 50psi -> au_out",
				)))
				Expect(units(ctx, key)).
					To(ConsistOf(channel.UnitUse{Channel: bar.Key(), Unit: ignored}))
			})

		It("Should keep the numbers of an older file of a graph", func(
			ctx SpecContext,
		) {
			graph := newArc(
				arc.TypeAutomation,
				pipeBase("au_graph", bar.Key(), out.Key()),
			)
			id := createDeleted(ctx, graph).ResourceID()
			var body map[string]any
			Expect(json.Unmarshal(
				MustSucceed(json.Marshal(MustSucceed(svc.Export(ctx, db, id)))), &body,
			)).To(Succeed())
			Expect(body).To(HaveKey("units"))
			delete(body, "units")
			body["version"], body["type"] = 4, "arc"
			body["name"] = "au_graph_file"
			var old imex.Envelope
			Expect(json.Unmarshal(MustSucceed(json.Marshal(body)), &old)).To(Succeed())
			move(ctx, bar, "kPa")
			Expect(units(ctx, MustSucceed(importFile(ctx, old)))).
				To(ConsistOf(channel.UnitUse{Channel: bar.Key(), Unit: ignored}))
		})

		It("Should refuse a unit of two lines", func(ctx SpecContext) {
			Expect(importFile(ctx, file(
				arc.TypeAutomation,
				"au_bar > 50 -> au_out",
				fmt.Sprintf(`[{"channel": %d, "unit": "k\nPa"}]`, bar.Key()),
			))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("units."+bar.Key().String()+".unit: ")),
				MatchError(ContainSubstring("must be one line of text")),
			))
		})
	})

	// labeled returns ch with text as its unit, as a person proposes it.
	labeled := func(ch channel.Channel, text string) channel.Channel {
		GinkgoHelper()
		return MustSucceed(channel.LabelUnit(ch, ch.Unit, text))
	}

	// affected returns the Arcs that the change of each stored channel to next affects.
	affected := func(ctx SpecContext, next ...channel.Channel) []channel.AffectedProgram {
		GinkgoHelper()
		var changes channel.Changes
		for _, ch := range next {
			changes = changes.With(retrieveChannel(ctx, ch.Name), ch)
		}
		return MustSucceed(svc.AffectedBy(ctx, changes))
	}

	// ignoring creates an Arc of source that ignores the unit bar of its channel,
	// which source names %s.
	ignoring := func(
		ctx SpecContext, t arc.Type, name, source string,
	) (arc.Key, channel.Channel) {
		GinkgoHelper()
		ch := late(ctx, name)
		key := create(ctx, t, name+"_arc", strings.ReplaceAll(source, "%s", name))
		Eventually(func() []channel.Key {
			b := retrieveArc(ctx, key).Base()
			return slices.Concat(b.Reads, b.Writes)
		}).Should(ContainElement(ch.Key()))
		label(ctx, &ch, "bar")
		adopt(ctx, first(ch), nil)
		return key, ch
	}

	Describe("BuildWithUnits", func() {
		// redeploy updates the task of the Arc with key with a build that uses units.
		redeploy := func(ctx SpecContext, key arc.Key) *task.Task {
			GinkgoHelper()
			b := MustSucceed(svc.BuildWithUnits(ctx, key))
			var tsk *task.Task
			Expect(write(ctx, func(w arc.Writer) (err error) {
				tsk, err = w.UpdateTask(
					ctx, key, arc.TaskUpdate{Rack: new(testRack.Key), Build: b},
				)
				return err
			})).To(Succeed())
			return tsk
		}

		It("Should make the Arc read its channels in their units", func(
			ctx SpecContext,
		) {
			key, _ := ignoring(
				ctx, arc.TypeAutomation, "bu_uses", "%s > 50psi -> au_out",
			)
			before := MustSucceed(svc.CompileProgram(ctx, key)).Program.WASM
			tsk := redeploy(ctx, key)
			Expect(units(ctx, key)).To(BeEmpty())
			after := MustSucceed(svc.CompileProgram(ctx, key)).Program
			Expect(after.WASM).ToNot(Equal(before))
			By("Building the Arc again, now that it reads the units")
			var again *task.Task
			build := MustSucceed(svc.Build(ctx, key))
			Expect(write(ctx, func(w arc.Writer) (err error) {
				again, err = w.UpdateTask(
					ctx, key, arc.TaskUpdate{Rack: new(testRack.Key), Build: build},
				)
				return err
			})).To(Succeed())
			Expect(again.ConfigHash).To(Equal(tsk.ConfigHash))
		})

		It("Should keep ignoring a unit that a channel gets after the build", func(
			ctx SpecContext,
		) {
			later := late(ctx, "bu_later")
			key, ch := ignoring(ctx, arc.TypeAutomation, "bu_race",
				"%s > 50psi or bu_later > 50psi -> au_out")
			used(ctx, key, ch.Key(), later.Key())
			b := MustSucceed(svc.BuildWithUnits(ctx, key))
			label(ctx, &later, "bar")
			adopt(ctx, first(later), nil)
			Expect(write(ctx, func(w arc.Writer) error {
				_, err := w.UpdateTask(
					ctx, key, arc.TaskUpdate{Rack: new(testRack.Key), Build: b},
				)
				return err
			})).To(Succeed())
			Expect(units(ctx, key)).To(ConsistOf(
				channel.UnitUse{Channel: later.Key(), Unit: ignored},
			))
		})

		It("Should refuse an Arc that does not compile with the units", func(
			ctx SpecContext,
		) {
			key, ch := ignoring(
				ctx, arc.TypeAutomation, "bu_refused", "%s > 50s -> au_out",
			)
			Expect(svc.BuildWithUnits(ctx, key)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("incompatible dimensions")),
			))
			Expect(units(ctx, key)).To(ConsistOf(
				channel.UnitUse{Channel: ch.Key(), Unit: ignored},
			))
		})

		It("Should fail for an Arc that does not exist", func(ctx SpecContext) {
			Expect(svc.BuildWithUnits(ctx, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("NewLSP", func() {
		// open opens raw as the document at doc.
		open := func(
			ctx SpecContext, doc uri.URI, raw string,
		) (*lsp.Server, *MockClient) {
			GinkgoHelper()
			server := MustSucceed(svc.NewLSP(lspConfig))
			DeferCleanup(func(ctx SpecContext) {
				Expect(server.Shutdown(ctx)).To(Succeed())
			})
			client := &MockClient{}
			server.SetClient(client)
			StartRun(server.Run)
			OpenArcDocument(server, ctx, doc, raw)
			return server, client
		}
		// document returns the URI of an editor of kind for the record with id.
		document := func(kind string, id resource.ID) uri.URI {
			escaped := strings.ReplaceAll(id.String(), ":", "%3A")
			return uri.URI("arc://" + kind + "/" + escaped + "/" + rand.Text())
		}
		// edit opens raw as the text of the Arc with key.
		edit := func(
			ctx SpecContext, key arc.Key, raw string,
		) (*lsp.Server, *MockClient, uri.URI) {
			GinkgoHelper()
			doc := document("text", arc.ResourceID(key))
			server, client := open(ctx, doc, raw)
			return server, client, doc
		}
		warning := func(message string) types.GomegaMatcher {
			return SatisfyAll(
				HaveField("Severity", protocol.DiagnosticSeverityWarning),
				WithTransform(DiagnosticMessage, Equal(message)),
			)
		}

		It("Should warn of each number that the units of the channels change", func(
			ctx SpecContext,
		) {
			key, _ := ignoring(
				ctx, arc.TypeAutomation, "ed_warn", "%s > 50psi -> au_out",
			)
			server, client, doc := edit(ctx, key, "ed_warn > 60psi -> au_out")
			Expect(client.Diagnostics()).To(ConsistOf(
				warning("with the units of the channels, 60psi is 4.13685 bar"),
			))
			By("Offering to keep the number, or to convert it")
			actions := MustSucceed(server.CodeAction(ctx, &protocol.CodeActionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: doc},
				Context: protocol.CodeActionContext{
					Diagnostics: client.Diagnostics(),
				},
			}))
			Expect(actions).To(HaveLen(2))
		})

		It("Should warn of a line that does not compile with the units", func(
			ctx SpecContext,
		) {
			const raw = "ed_refused > 50s -> au_out"
			key, _ := ignoring(ctx, arc.TypeAutomation, "ed_refused", raw)
			_, client, _ := edit(ctx, key, raw)
			Expect(client.Diagnostics()).To(ConsistOf(SatisfyAll(
				HaveField("Severity", protocol.DiagnosticSeverityWarning),
				WithTransform(DiagnosticMessage, SatisfyAll(
					HavePrefix("with the units of the channels, "),
					ContainSubstring("incompatible dimensions"),
				)),
			)))
		})

		It("Should stop warning once the Arc uses the units", func(ctx SpecContext) {
			const raw = "ed_used > 50psi -> au_out"
			key, _ := ignoring(ctx, arc.TypeAutomation, "ed_used", raw)
			_, client, _ := edit(ctx, key, raw)
			Expect(client.Diagnostics()).To(HaveLen(1))
			build := MustSucceed(svc.BuildWithUnits(ctx, key))
			Expect(write(ctx, func(w arc.Writer) error {
				_, err := w.UpdateTask(
					ctx, key, arc.TaskUpdate{Rack: new(testRack.Key), Build: build},
				)
				return err
			})).To(Succeed())
			Eventually(client.Diagnostics).Should(BeEmpty())
		})

		It("Should warn once the Arc starts to ignore a unit", func(ctx SpecContext) {
			const raw = "ed_late > 50psi -> au_out"
			ch := late(ctx, "ed_late")
			key := create(ctx, arc.TypeAutomation, "ed_late_arc", raw)
			used(ctx, key, ch.Key())
			_, client, _ := edit(ctx, key, raw)
			Expect(client.Diagnostics()).To(BeEmpty())
			label(ctx, &ch, "bar")
			adopt(ctx, first(ch), nil)
			Eventually(client.Diagnostics).Should(ConsistOf(
				warning("with the units of the channels, 50psi is 3.44738 bar"),
			))
		})

		It("Should warn in the editor of a calculation", func(ctx SpecContext) {
			ch := late(ctx, "ed_calc")
			calculations := calctestutil.Creator{
				DB: db, Channel: channelSvc, Calculation: calculationSvc,
			}
			const raw = "return ed_calc + 1psi"
			output := MustSucceed(calculations.Create(ctx, calctestutil.Calculation{
				Name: "ed_calc_out", Expression: raw,
			}))
			label(ctx, &ch, "bar")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return calculationSvc.ChangeUnits(ctx, tx, first(ch), nil)
			})).To(Succeed())
			// The fragment says that the document is the body of a function.
			doc := document("block", output.ResourceID()) + "#eyJpc19ibG9jayI6dHJ1ZX0"
			_, client := open(ctx, doc, raw)
			Expect(client.Diagnostics()).To(ConsistOf(
				warning("with the units of the channels, 1psi is 0.0689476 bar"),
			))
			By("Dropping the warning once the calculation follows the unit")
			calc := MustSucceed(calculations.CalculationOf(ctx, output.Key()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := calculationSvc.NewWriter(tx).Apply(
					ctx,
					calc.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: "return ed_calc * 2",
					}),
				)
				return err
			})).To(Succeed())
			Eventually(client.Diagnostics).Should(BeEmpty())
		})

		It("Should show an error only while the record uses the unit", func(
			ctx SpecContext,
		) {
			const raw = "ed_error > 50psi -> au_out"
			refused := ContainElement(SatisfyAll(
				HaveField("Severity", protocol.DiagnosticSeverityError),
				WithTransform(DiagnosticMessage, ContainSubstring("incompatible")),
			))
			ch := late(ctx, "ed_error")
			key := create(ctx, arc.TypeAutomation, "ed_error_arc", raw)
			used(ctx, key, ch.Key())
			label(ctx, &ch, "K")
			_, client, _ := edit(ctx, key, raw)
			Expect(client.Diagnostics()).To(refused)
			adopt(ctx, first(ch), nil)
			Eventually(client.Diagnostics).ShouldNot(refused)
			By("Refusing the same text in a document of no record")
			_, client = open(ctx, "arc://text/new", raw)
			Expect(client.Diagnostics()).To(refused)
		})

		It("Should not warn for an Arc that follows its channels", func(
			ctx SpecContext,
		) {
			const raw = "au_bar > 50psi -> au_out"
			key := create(ctx, arc.TypeAutomation, "ed_follows", raw)
			_, client, _ := edit(ctx, key, raw)
			Expect(client.Diagnostics()).To(BeEmpty())
		})
	})

	Describe("UnitChanges", func() {
		It("Should name each number that changes, with its line", func(
			ctx SpecContext,
		) {
			key, _ := ignoring(ctx, arc.TypeAutomation, "uc_lines",
				"uc_lines > 50psi -> au_out\n\nuc_lines * 2 -> au_bar\n"+
					"uc_lines + 1psi -> au_plain")
			Expect(svc.UnitChanges(ctx, key)).To(Equal([]channel.AffectedProgram{{
				Record: arc.ResourceID(key),
				Name:   "uc_lines_arc",
				Changes: []channel.ProgramChange{
					{Line: 1, Message: "50psi is 3.44738 bar"},
					{Line: 4, Message: "1psi is 0.0689476 bar"},
				},
			}}))
		})

		It("Should name each number that changes in a module", func(ctx SpecContext) {
			key, _ := ignoring(ctx, arc.TypeModule, "uc_module",
				"export func hot() bool { return %s > 50psi }")
			Expect(svc.UnitChanges(ctx, key)).To(ConsistOf(HaveField(
				"Changes",
				ConsistOf(
					channel.ProgramChange{Line: 1, Message: "50psi is 3.44738 bar"},
				),
			)))
		})

		It("Should tell that the program does not compile with the unit", func(
			ctx SpecContext,
		) {
			key, _ := ignoring(
				ctx, arc.TypeAutomation, "uc_refused", "%s > 50s -> au_out",
			)
			Expect(svc.UnitChanges(ctx, key)).To(ConsistOf(HaveField(
				"Changes",
				ConsistOf(SatisfyAll(
					HaveField("Line", BeEquivalentTo(1)),
					HaveField("Refused", BeTrue()),
					HaveField("Message", ContainSubstring("incompatible")),
				)),
			)))
		})

		DescribeTable("Should name a channel that it then takes in another unit",
			func(
				ctx SpecContext, name, source string, changes ...channel.ProgramChange,
			) {
				key, ch := ignoring(ctx, arc.TypeAutomation, name, source)
				move(ctx, ch, "psi")
				Expect(svc.UnitChanges(ctx, key)).
					To(ConsistOf(HaveField("Changes", ConsistOf(changes))))
			},
			Entry("with a number in that unit", "uc_moved", "%s > 50psi -> au_out",
				channel.ProgramChange{Message: "takes uc_moved in psi, not in bar"}),
			Entry("with a number in another unit",
				"uc_moved_kpa", "%s > 50kPa -> au_out",
				channel.ProgramChange{Message: "takes uc_moved_kpa in psi, not in bar"},
				channel.ProgramChange{Line: 1, Message: "50kPa is 7.25189 psi"}),
		)

		It("Should return nothing for an Arc that ignores no unit", func(
			ctx SpecContext,
		) {
			key := create(
				ctx, arc.TypeAutomation, "uc_follows", "au_bar > 50psi -> au_out",
			)
			Expect(svc.UnitChanges(ctx, key)).To(BeEmpty())
		})

		It("Should fail for an Arc that does not exist", func(ctx SpecContext) {
			Expect(svc.UnitChanges(ctx, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("AffectedBy with a corrected unit", func() {
		It(
			"Should name a graph that kept its unit when the samples convert in another way",
			func(ctx SpecContext) {
				chs := []channel.Channel{{
					Name:     "lc_input",
					Virtual:  true,
					DataType: telem.Float64T,
					Unit:     1,
					Units:    map[channel.UnitKey]string{0: "psi", 1: "bar"},
				}}
				createChannels(ctx, chs)
				b := pipeBase("lc_graph", chs[0].Key(), plain.Key())
				b.Units = []channel.UnitUse{{Channel: chs[0].Key()}}
				createDeleted(ctx, newAutomation(b))
				Expect(affected(ctx, labeled(chs[0], "kPa"))).
					To(ConsistOf(HaveField("Changes", ConsistOf(channel.ProgramChange{
						Message: "converts each new sample from kPa to psi",
					}))))
			},
		)

		DescribeTable("Should name what the new label changes",
			func(ctx SpecContext, source, text string, matcher types.GomegaMatcher) {
				ch := late(ctx, "lc_input")
				label(ctx, &ch, "psi")
				key := create(ctx, arc.TypeAutomation, "lc_arc", source)
				used(ctx, key, ch.Key())
				effects := affected(ctx, labeled(ch, text))
				Expect(effects).To(matcher)
			},
			Entry("a number in a unit", "lc_input > 50psi -> au_out", "bar",
				ConsistOf(HaveField("Changes", ConsistOf(
					channel.ProgramChange{Line: 1, Message: "50psi is 3.44738 bar"},
				)))),
			Entry("a number that a line holds twice",
				"(lc_input > 50psi) and not (lc_input > 50psi) -> au_out", "bar",
				ConsistOf(HaveField("Changes", ConsistOf(
					channel.ProgramChange{Line: 1, Message: "50psi is 3.44738 bar"},
				)))),
			Entry("a write", "lc_input -> au_bar", "kPa",
				ConsistOf(HaveField("Changes", ConsistOf(
					channel.ProgramChange{
						Line: 1, Message: "lc_input converts from kPa to bar",
					},
				)))),
			Entry("a conversion that is gone", "lc_input -> au_bar", "bar",
				ConsistOf(HaveField("Changes", ConsistOf(
					channel.ProgramChange{
						Line:    1,
						Message: "lc_input converts from psi to bar until this change",
					},
				)))),
			Entry("a number with no unit", "lc_input > 50 -> au_out", "bar", BeEmpty()),
			Entry("the text that the unit has", "lc_input > 50psi -> au_out", "psi",
				BeEmpty()),
		)

		It("Should name the numbers of an Arc with an error on another line", func(
			ctx SpecContext,
		) {
			ch := late(ctx, "lc_broken")
			label(ctx, &ch, "psi")
			key := create(
				ctx, arc.TypeAutomation, "lc_breaking", "lc_broken > 50psi -> au_out\n",
			)
			used(ctx, key, ch.Key())
			breakArc(ctx, key)
			Expect(affected(ctx, labeled(ch, "bar"))).
				To(ConsistOf(HaveField("Changes", ConsistOf(
					channel.ProgramChange{Line: 1, Message: "50psi is 3.44738 bar"},
				))))
		})

		DescribeTable(
			"Should name a program that kept a unit whose label changes",
			func(ctx SpecContext, name string, corrected func(channel.Channel) channel.UnitKey) {
				ch := late(ctx, name)
				label(ctx, &ch, "psi")
				key := create(
					ctx,
					arc.TypeAutomation,
					name+"_arc",
					name+" > 50 -> au_out",
				)
				used(ctx, key, ch.Key())
				move(ctx, ch, "bar")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
						ch.Key(): {Moved: true, Key: ch.Unit, Old: "psi", New: "bar"},
					}, nil)
				})).To(Succeed())
				next := retrieveChannel(ctx, name)
				next.Units = maps.Clone(next.Units)
				next.Units[corrected(next)] = "kPa"
				Expect(affected(ctx, next)).To(ConsistOf(
					HaveField("Record", arc.ResourceID(key)),
				))
			},
			Entry("the unit that it reads", "lc_kept_old",
				func(c channel.Channel) channel.UnitKey {
					key, _ := channel.UnitOf(c, []channel.UnitUse{{
						Channel: c.Key(), Unit: channel.UnitKey(telem.UnknownUnit),
					}})
					return key
				}),
			Entry("the unit of the channel", "lc_kept_new",
				func(c channel.Channel) channel.UnitKey { return c.Unit }),
		)

		It("Should find a change in a module that the program imports", func(
			ctx SpecContext,
		) {
			ch := late(ctx, "lc_shared")
			label(ctx, &ch, "psi")
			module := create(ctx, arc.TypeModule, "lc_module",
				"export func hot() bool { return lc_shared > 50psi }")
			used(ctx, module, ch.Key())
			key := create(ctx, arc.TypeAutomation, "lc_importer",
				"import time\nimport lc_module\n\n"+
					"time.interval(1s) -> lc_module.hot() -> au_out")
			used(ctx, key, ch.Key())
			Expect(affected(ctx, labeled(ch, "bar"))).To(ConsistOf(
				channel.AffectedProgram{
					Record: arc.ResourceID(module),
					Name:   "lc_module",
					Changes: []channel.ProgramChange{
						{Line: 1, Message: "50psi is 3.44738 bar"},
					},
				},
				channel.AffectedProgram{
					Record: arc.ResourceID(key),
					Name:   "lc_importer",
					Changes: []channel.ProgramChange{{
						Message: "the program, or a module that it imports, " +
							"converts other numbers",
					}},
				},
			))
		})

		It("Should name a module that exports a number in the unit", func(
			ctx SpecContext,
		) {
			ch := late(ctx, "lc_exported")
			label(ctx, &ch, "psi")
			module := create(
				ctx, arc.TypeModule, "lc_exporter", "export gain := lc_exported * 2.0",
			)
			used(ctx, module, ch.Key())
			Expect(affected(ctx, labeled(ch, "bar"))).To(ConsistOf(
				channel.AffectedProgram{
					Record: arc.ResourceID(module),
					Name:   "lc_exporter",
					Changes: []channel.ProgramChange{{
						Message: "the module converts other numbers, or exports one " +
							"in another unit",
					}},
				},
			))
		})

		It("Should leave out an Arc that ignores the unit", func(ctx SpecContext) {
			ch := late(ctx, "lc_ignored")
			key := create(
				ctx, arc.TypeAutomation, "lc_ignoring", "lc_ignored > 50psi -> au_out",
			)
			used(ctx, key, ch.Key())
			By("Giving the channel its first unit")
			Expect(affected(ctx, labeled(ch, "bar"))).To(BeEmpty())
			label(ctx, &ch, "bar")
			adopt(ctx, first(ch), nil)
			By("Correcting the unit")
			Expect(affected(ctx, labeled(ch, "kPa"))).To(BeEmpty())
		})
	})

	Describe("AffectedBy with another data type", func() {
		var in, whole channel.Channel
		BeforeEach(func(ctx SpecContext) {
			chs := []channel.Channel{{Name: "dt_in"}, {Name: "dt_whole"}}
			for i := range chs {
				chs[i].Virtual, chs[i].DataType = true, telem.Int16T
			}
			createChannels(ctx, chs)
			in, whole = chs[0], chs[1]
		})
		decimals := func(ch channel.Channel) channel.Channel {
			ch.DataType = telem.Float64T
			return ch
		}
		refuses := ConsistOf(HaveField("Changes", ConsistOf(
			HaveField("Refused", BeTrue()),
		)))

		DescribeTable("Should name a text that does not compile with it",
			func(ctx SpecContext, source string, matcher types.GomegaMatcher) {
				key := create(ctx, arc.TypeAutomation, "dt_arc", source)
				used(ctx, key, in.Key())
				Expect(affected(ctx, decimals(in))).To(matcher)
			},
			Entry("writes it to a whole number", "dt_in -> dt_whole", refuses),
			Entry("only compares it", "dt_in > 50 -> au_out", BeEmpty()),
		)

		It("Should name a text whose own value the channel does not take", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "dt_arc", "dt_in -> dt_whole")
			used(ctx, key, in.Key())
			Expect(affected(ctx, decimals(whole))).To(refuses)
		})

		It("Should name nothing when each channel of a text changes with it", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, "dt_arc", "dt_in -> dt_whole")
			used(ctx, key, in.Key())
			Expect(affected(ctx, decimals(in), decimals(whole))).To(BeEmpty())
		})

		It("Should name a graph that does not compile with it", func(ctx SpecContext) {
			createDeleted(ctx, newAutomation(
				pipeBase("dt_graph", in.Key(), whole.Key()),
			))
			Expect(affected(ctx, decimals(in))).To(refuses)
		})

		It("Should leave out a graph that did not compile before", func(
			ctx SpecContext,
		) {
			flag := retrieveChannel(ctx, "au_out")
			createDeleted(ctx, newAutomation(
				pipeBase("dt_graph", in.Key(), flag.Key()),
			))
			Expect(affected(ctx, decimals(in))).To(BeEmpty())
		})
	})

	Describe("AffectedBy with another unit", func() {
		// input creates a channel of dt in psi.
		input := func(
			ctx SpecContext, name string, dt telem.DataType,
		) channel.Channel {
			GinkgoHelper()
			chs := []channel.Channel{{
				Name:     name,
				Virtual:  true,
				DataType: dt,
				Units:    map[channel.UnitKey]string{0: "psi"},
			}}
			createChannels(ctx, chs)
			return chs[0]
		}
		changes := func(matchers ...any) types.GomegaMatcher {
			return ConsistOf(HaveField("Changes", ConsistOf(matchers...)))
		}
		// to returns ch with new samples in the unit that text names.
		to := func(ch channel.Channel, text string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(channel.SetUnitPayload{Unit: text}.Handle(ch))
		}
		skips := channel.ProgramChange{
			Message: "skips each new sample, since V does not convert to psi",
		}
		writes := channel.ProgramChange{
			Message: "writes each sample in psi, which does not convert to V",
		}

		It("Should name a graph whose node takes the channel", func(ctx SpecContext) {
			ch := input(ctx, "mc_input", telem.Float64T)
			sink := input(ctx, "mc_sink", telem.Float64T)
			createDeleted(ctx, newAutomation(
				pipeBase("mc_graph", ch.Key(), sink.Key()),
			))
			Expect(affected(ctx, to(ch, "V"))).To(changes(skips))
			Expect(affected(ctx, to(ch, "bar"))).To(BeEmpty())
			By("Naming the graph whose node writes the channel")
			Expect(affected(ctx, to(sink, "V"))).To(changes(writes))
			Expect(affected(ctx, to(sink, "bar"))).To(BeEmpty())
		})

		DescribeTable("Should name what the program loses",
			func(
				ctx SpecContext,
				dt telem.DataType,
				source, text string,
				matcher types.GomegaMatcher,
			) {
				ch := input(ctx, "mc_input", dt)
				key := create(ctx, arc.TypeAutomation, "mc_arc", source)
				Eventually(func() []channel.Key {
					b := retrieveArc(ctx, key).Base()
					return slices.Concat(b.Reads, b.Writes)
				}).Should(ContainElement(ch.Key()))
				Expect(affected(ctx, to(ch, text))).To(matcher)
				By("Changing nothing")
				Expect(units(ctx, key)).To(BeEmpty())
			},
			Entry("samples that convert", telem.Float64T,
				"mc_input > 50psi -> au_out", "bar", BeEmpty()),
			Entry("samples that do not convert", telem.Float64T,
				"mc_input > 50psi -> au_out", "V", changes(skips)),
			Entry("samples with no unit", telem.Float64T,
				"mc_input > 50psi -> au_out", "", BeEmpty()),
			Entry("whole numbers in another unit", telem.Int16T,
				"mc_input > 50 -> au_out", "bar", changes(channel.ProgramChange{
					Message: "cuts the fraction of each converted sample until its " +
						"next deploy",
				})),
			Entry("a program that takes only whole numbers", telem.Int16T,
				"import time\n\n"+
					"func odd() bool { return mc_input % i16(2) == i16(1) }\n"+
					"time.interval(1s) -> odd() -> au_out",
				"bar", ConsistOf(HaveField("Changes", HaveEach(SatisfyAll(
					HaveField("Refused", BeTrue()),
					HaveField("Line", BeEquivalentTo(3)),
				))))),
			Entry("the unit that the channel has", telem.Int16T,
				"mc_input > 50 -> au_out", "psi", BeEmpty()),
			Entry("a program that writes a unit that does not convert", telem.Float64T,
				"au_plain * 2 -> mc_input", "V", changes(writes)),
			Entry("a program that writes a unit that converts", telem.Float64T,
				"au_plain * 2 -> mc_input", "bar", BeEmpty()),
			Entry("a program that writes only whole numbers", telem.Int16T,
				"import time\n\nfunc three() i16 { return 3 }\n"+
					"time.interval(1s) -> three() -> mc_input",
				"bar", changes(SatisfyAll(
					HaveField("Refused", BeTrue()),
					HaveField("Line", BeEquivalentTo(4)),
				))),
			Entry("a program that writes a whole number as any type", telem.Int16T,
				"3 -> mc_input", "bar", BeEmpty()),
		)

		It("Should not say again that a broken Arc is refused", func(ctx SpecContext) {
			ch := input(ctx, "mc_broken", telem.Int16T)
			key := create(ctx, arc.TypeAutomation, "mc_breaking", "import time\n\n"+
				"func odd() bool { return mc_broken % i16(2) == i16(1) }\n"+
				"time.interval(1s) -> odd() -> au_out\n")
			used(ctx, key, ch.Key())
			breakArc(ctx, key)
			Expect(affected(ctx, to(ch, "bar"))).To(changes(
				HaveField("Refused", BeFalse()),
			))
		})

		It("Should leave out an Arc that skipped the samples before", func(
			ctx SpecContext,
		) {
			ch := input(ctx, "mc_skipped", telem.Float64T)
			key := create(
				ctx, arc.TypeAutomation, "mc_skipping", "mc_skipped > 50psi -> au_out",
			)
			used(ctx, key, ch.Key())
			unitMove := channel.UnitChange{Moved: true, Old: "psi", New: "V"}
			move(ctx, ch, "V")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(ctx, tx, map[channel.Key]channel.UnitChange{
					ch.Key(): unitMove,
				}, nil)
			})).To(Succeed())
			volts := retrieveChannel(ctx, "mc_skipped")
			Expect(affected(ctx, to(volts, "A"))).To(BeEmpty())
		})

		It("Should name an Arc that keeps another unit than the first one", func(
			ctx SpecContext,
		) {
			chs := []channel.Channel{{
				Name:     "mc_back",
				Virtual:  true,
				DataType: telem.Float64T,
				Unit:     2,
				Units:    map[channel.UnitKey]string{0: "psi", 1: "V", 2: ""},
			}}
			createChannels(ctx, chs)
			b := pipeBase("mc_graph", chs[0].Key(), plain.Key())
			b.Units = []channel.UnitUse{{Channel: chs[0].Key(), Unit: 1}}
			createDeleted(ctx, newAutomation(b))
			back := to(chs[0], "psi")
			Expect(affected(ctx, back)).To(changes(channel.ProgramChange{
				Message: "skips each new sample, since psi does not convert to V",
			}))
		})

		It("Should compile a module and its importer in the unit that each keeps", func(
			ctx SpecContext,
		) {
			ch := input(ctx, "mc_shared", telem.Int16T)
			module := create(ctx, arc.TypeModule, "mc_module",
				"export func hot() bool { return mc_shared > 50 }")
			used(ctx, module, ch.Key())
			key := create(ctx, arc.TypeAutomation, "mc_importer",
				"import time\nimport mc_module\n\n"+
					"time.interval(1s) -> mc_module.hot() -> au_out")
			used(ctx, key, ch.Key())
			Expect(affected(ctx, to(ch, "bar"))).To(ConsistOf(SatisfyAll(
				HaveField("Record", arc.ResourceID(key)),
				HaveField("Changes", ConsistOf(HaveField("Refused", BeFalse()))),
			)))
		})

		It("Should return nothing for the first unit", func(ctx SpecContext) {
			ch := late(ctx, "mc_first")
			key := create(
				ctx, arc.TypeAutomation, "mc_before", "mc_first > 50 -> au_out",
			)
			used(ctx, key, ch.Key())
			Expect(affected(ctx, to(ch, "bar"))).To(BeEmpty())
		})

		DescribeTable("Should name an Arc that skips samples whose unit was not known",
			func(ctx SpecContext, edit func(channel.Channel, string) channel.Channel) {
				ch := input(ctx, "mc_unknown", telem.Float64T)
				key := create(
					ctx, arc.TypeAutomation, "mc_plain", "mc_unknown > 50 -> au_out",
				)
				used(ctx, key, ch.Key())
				move(ctx, ch, "")
				unknown := retrieveChannel(ctx, "mc_unknown")
				Expect(affected(ctx, edit(unknown, "V"))).To(changes(skips))
			},
			Entry("once new ones are in a unit", to),
			Entry("once they are in a unit too", labeled),
		)
	})
})
