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
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Compile keys", Ordered, func() {
	var in, out, other channel.Channel
	createArc := func(ctx SpecContext, t arc.Type, b arc.Base) arc.Arc {
		GinkgoHelper()
		return createDeleted(ctx, newArc(t, b))
	}
	textBase := func(name, raw string) arc.Base {
		return arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}
	}
	// lists returns the stored reads and writes of the Arc with key.
	lists := func(ctx SpecContext, key arc.Key) func() [2][]channel.Key {
		return func() [2][]channel.Key {
			b := retrieveArc(ctx, key).Base()
			return [2][]channel.Key{b.Reads, b.Writes}
		}
	}
	keys := func(chs ...channel.Channel) []channel.Key {
		out := make([]channel.Key, len(chs))
		for i, ch := range chs {
			out[i] = ch.Key()
		}
		return out
	}
	var editor uint32 = 500
	// overwrite replaces the text of the Arc with key by raw.
	overwrite := func(ctx SpecContext, key arc.Key, raw string) {
		GinkgoHelper()
		editor++
		replaceText(ctx, retrieveArc(ctx, key).Base(), editor, "ck", raw)
	}
	configHash := func(ctx SpecContext, key task.Key) func() string {
		return func() string {
			var tsk task.Task
			Expect(taskSvc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&tsk).
				Exec(ctx, db)).To(Succeed())
			return tsk.ConfigHash
		}
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		for _, ch := range []*channel.Channel{&in, &out, &other} {
			ch.Virtual, ch.DataType = true, telem.Float64T
		}
		in.Handle, out.Handle, other.Handle = "ck_in", "ck_out", "ck_other"
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			for _, ch := range []*channel.Channel{&in, &out, &other} {
				if err := channelSvc.NewWriter(tx).Create(ctx, ch); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	})

	It(
		"Should store the channels that an automation with no task reads and writes",
		func(
			ctx SpecContext,
		) {
			a := createArc(
				ctx,
				arc.TypeAutomation,
				textBase("ck_a", "ck_in * 2.0 -> ck_out"),
			)
			Eventually(lists(ctx, a.Base().Key)).
				Should(Equal([2][]channel.Key{keys(in), keys(out)}))
		},
	)

	It(
		"Should attach a create that carries the lists to each commit that stores them",
		func(ctx SpecContext) {
			key := uuid.New()
			var (
				mu      sync.Mutex
				sets    = make(set.Set[uint64])
				creates = make(map[uint64]arc.Arc)
			)
			DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
				for _, ch := range c.Changes {
					if ch.Record.Table == "arc" &&
						ch.Record.Key == gorp.FormatKey(key) &&
						ch.Kind != gorp.ChangeDelete {
						mu.Lock()
						sets.Add(c.Seq)
						mu.Unlock()
					}
				}
			}))
			DeferCleanup(svc.OnAction(
				func(_ context.Context, b actions.Scoped[arc.Key, arc.Action]) {
					if b.Key != key {
						return
					}
					for _, a := range b.Actions {
						if a.Type == arc.ActionTypeCreate {
							mu.Lock()
							creates[b.Seq] = a.Create.Arc
							mu.Unlock()
						}
					}
				},
			))
			b := textBase("ck_batch", "ck_in * 2.0 -> ck_out")
			b.Key = key
			createArc(ctx, arc.TypeAutomation, b)
			want := [2][]channel.Key{keys(in), keys(out)}
			Eventually(lists(ctx, key)).Should(Equal(want))
			deploy(ctx, key)
			mu.Lock()
			defer mu.Unlock()
			Expect(sets).ToNot(BeEmpty())
			for seq := range sets {
				Expect(creates).To(HaveKey(seq))
			}
			var last uint64
			for seq := range creates {
				last = max(last, seq)
			}
			stored := creates[last].Base()
			Expect([2][]channel.Key{stored.Reads, stored.Writes}).To(Equal(want))
		},
	)

	DescribeTable(
		"Should keep the slots of channel parameters out of the stored and deployed "+
			"lists of an edited Arc",
		func(ctx SpecContext, raw string, reads, writes []*channel.Channel) {
			stored := func(chs []*channel.Channel) []channel.Key {
				if len(chs) == 0 {
					return nil
				}
				return keys(lo.FromSlicePtr(chs)...)
			}
			a := createArc(
				ctx,
				arc.TypeAutomation,
				textBase("ck_slots", "ck_in * 2.0 -> ck_out"),
			)
			Eventually(lists(ctx, a.Base().Key)).
				Should(Equal([2][]channel.Key{keys(in), keys(out)}))
			overwrite(ctx, a.Base().Key, raw)
			deploy(ctx, a.Base().Key)
			want := [2][]channel.Key{stored(reads), stored(writes)}
			Eventually(lists(ctx, a.Base().Key)).Should(Equal(want))
			Expect(deployed(ctx, a.Base().Key)()).To(Equal(want))
		},
		Entry(
			"a function that writes through a channel parameter",
			`func count(target chan f64) {
	target = 1.0
}
ck_other => main()
sequence main() {
	stage first {
		ck_in > 25.0 => count(target=ck_out)
	}
}`,
			[]*channel.Channel{&in, &other},
			[]*channel.Channel{&out},
		),
		Entry(
			"a function that reads through a channel parameter",
			`func positional_read(src chan f64) f64 {
	if src == 1.0 {
		return 1.0
	}
	return 0.0
}
ck_other -> positional_read(ck_in) -> ck_out`,
			[]*channel.Channel{&in, &other},
			[]*channel.Channel{&out},
		),
		Entry(
			"a function that no flow calls and that writes through a channel parameter",
			`func count(target chan f64) {
	target = 1.0
}
ck_other => main()
sequence main() {
	v f64 := 0.0
	ck_in -> v
}`,
			[]*channel.Channel{&in, &other},
			nil,
		),
	)

	It("Should fill the lists of a stored Arc only when FillLists runs", func(
		ctx SpecContext,
	) {
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_fill", "ck_in * 2.0 -> ck_out"),
		)
		key := a.Base().Key
		want := [2][]channel.Key{keys(in), keys(out)}
		Eventually(lists(ctx, key)).Should(Equal(want))
		var stored arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		b := stored.Base()
		b.Reads, b.Writes = nil, nil
		stored.SetBase(b)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, &stored)
		})).To(Succeed())
		started := MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
			DB:               db,
			Table:            arcTable,
			Channel:          channelSvc,
			Group:            groupSvc,
			Task:             taskSvc,
			MatchTasks:       arcTaskSvc.MatchArcs,
			Status:           statusSvc,
			Calculation:      calculationSvc,
			ImEx:             imex.NewService(),
			TaskSyncDebounce: 5 * telem.Millisecond,
		}))
		StartRun(started.Run)
		Consistently(lists(ctx, key)).
			WithTimeout(100 * time.Millisecond).
			Should(Equal([2][]channel.Key{nil, nil}))
		Expect(started.FillLists(ctx)).To(Succeed())
		Eventually(lists(ctx, key)).Should(Equal(want))
	})

	Describe("StoreLists", func() {
		// store stores lists for each Arc as a Core start after an upgrade does, and
		// returns those of the Arc with key at the end of the transaction.
		store := func(ctx SpecContext, key arc.Key) (stored [2][]channel.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.StoreLists(ctx, tx); err != nil {
					return err
				}
				var a arc.Arc
				err := svc.NewRetrieve().
					Where(arc.MatchKeys(key)).
					Entry(&a).
					Exec(ctx, tx)
				stored = [2][]channel.Key{a.Base().Reads, a.Base().Writes}
				return err
			})).To(Succeed())
			return stored
		}
		// createWith creates an Arc that holds lists of want, and then replaces them
		// with held.
		createWith := func(ctx SpecContext, want, held [2][]channel.Key) arc.Key {
			GinkgoHelper()
			key := createArc(
				ctx, arc.TypeAutomation, textBase("ck_store", "ck_in * 2.0 -> ck_out"),
			).Base().Key
			Eventually(lists(ctx, key)).Should(Equal(want))
			a := retrieveArc(ctx, key)
			b := a.Base()
			b.Reads, b.Writes = held[0], held[1]
			a.SetBase(b)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, &a)
			})).To(Succeed())
			return key
		}

		It("Should store the lists of an Arc with none", func(ctx SpecContext) {
			want := [2][]channel.Key{keys(in), keys(out)}
			key := createWith(ctx, want, [2][]channel.Key{})
			Expect(store(ctx, key)).To(Equal(want))
		})

		It("Should complete the lists of an Arc with a part of them", func(
			ctx SpecContext,
		) {
			want := [2][]channel.Key{keys(in), keys(out)}
			key := createWith(ctx, want, [2][]channel.Key{keys(in), nil})
			Expect(store(ctx, key)).To(Equal(want))
		})

		It("Should keep the lists of an Arc that does not compile", func(
			ctx SpecContext,
		) {
			want := [2][]channel.Key{keys(in), keys(out)}
			key := createWith(ctx, want, want)
			overwrite(ctx, key, "ck_in * -> ck_out")
			Expect(store(ctx, key)).To(Equal(want))
		})
	})

	It("Should keep the lists when an edit does not compile", func(ctx SpecContext) {
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_in * 2.0 -> ck_out"),
		)
		want := [2][]channel.Key{keys(in), keys(out)}
		Eventually(lists(ctx, a.Base().Key)).Should(Equal(want))
		key := deploy(ctx, a.Base().Key)
		compiled := configHash(ctx, key)()
		overwrite(ctx, a.Base().Key, "ck_in * -> ck_out")
		// The resync of the edit hashes the text that does not compile.
		Eventually(configHash(ctx, key)).ShouldNot(Equal(compiled))
		Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().
			To(MatchError(ContainSubstring("syntax error: extraneous input '->'")))
		Expect(lists(ctx, a.Base().Key)()).To(Equal(want))
	})

	It("Should write no Arc at a resync whose lists are equal", func(ctx SpecContext) {
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_in * 2.0 -> ck_out"),
		)
		Eventually(lists(ctx, a.Base().Key)).
			Should(Equal([2][]channel.Key{keys(in), keys(out)}))
		key := deploy(ctx, a.Base().Key)
		compiled := configHash(ctx, key)()
		var writes atomic.Int32
		stop := db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
			for _, ch := range c.Changes {
				if ch.Record.Table == string(resource.TypeArc) &&
					ch.Record.Key == a.Base().Key.String() {
					writes.Add(1)
				}
			}
		})
		DeferCleanup(stop)
		overwrite(ctx, a.Base().Key, "ck_in * 3.0 -> ck_out")
		// A new program with the same channels: the resync writes the task alone, so
		// the edit is the one write of the Arc.
		Eventually(configHash(ctx, key)).ShouldNot(Equal(compiled))
		Expect(writes.Load()).To(BeEquivalentTo(1))
	})

	It("Should store the channels that the functions of a graph read and write", func(
		ctx SpecContext,
	) {
		g := graph.Graph{
			Functions: ir.Functions{{
				Key:     "double",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
				Body:    ir.Body{Raw: "{\n\treturn ck_in * 2.0\n}"},
			}},
			Nodes: graph.Nodes{{Key: "calc"}, {Key: "sink"}},
			Edges: graph.Edges{{
				Key:    "edge",
				Source: ir.Handle{Node: "calc", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
			}},
			Inputs: map[string]msgpack.EncodedJSON{
				"calc": {"type": "double"},
				"sink": {"type": "write", "channel": float64(out.Key())},
			},
		}
		a := createArc(ctx, arc.TypeAutomation, arc.Base{
			Name:   "ck_fn",
			Source: arc.Source{Variant: arc.GraphSource{Graph: g}},
		})
		// The node config of sink references ck_out, so only the function's channels
		// are in the lists.
		Eventually(lists(ctx, a.Base().Key)).
			Should(Equal([2][]channel.Key{keys(in), nil}))
		Expect(uses(ctx, out)).To(ContainElement(arcTarget(a.Base().Key)))
	})

	It(
		"Should store the lists of the next compile after an edit",
		func(ctx SpecContext) {
			a := createArc(
				ctx,
				arc.TypeAutomation,
				textBase("ck_a", "ck_in * 2.0 -> ck_out"),
			)
			Eventually(lists(ctx, a.Base().Key)).
				Should(Equal([2][]channel.Key{keys(in), keys(out)}))
			overwrite(ctx, a.Base().Key, "ck_other * 2.0 -> ck_out")
			Eventually(lists(ctx, a.Base().Key)).
				Should(Equal([2][]channel.Key{keys(other), keys(out)}))
		},
	)

	It(
		"Should store the channels that a module's functions read",
		func(ctx SpecContext) {
			m := createArc(ctx, arc.TypeModule, textBase(
				"ck_m",
				"export func f() {t u8} f64 { return ck_in }",
			))
			Eventually(lists(ctx, m.Base().Key)).
				Should(Equal([2][]channel.Key{keys(in), nil}))
		},
	)

	It("Should refuse a create that sends a list", func(ctx SpecContext) {
		b := textBase("ck_a", "ck_in * 2.0 -> ck_out")
		b.Reads = keys(other)
		a := newArc(arc.TypeAutomation, b)
		Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) })).
			To(And(
				MatchError(ContainSubstring(
					"reads and writes: set by the Core at each compile",
				)),
				MatchError(validate.ErrValidation),
			))
	})

	It("Should leave the lists out of an export", func(ctx SpecContext) {
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_in * 2.0 -> ck_out"),
		)
		Eventually(lists(ctx, a.Base().Key)).
			Should(Equal([2][]channel.Key{keys(in), keys(out)}))
		env := MustSucceed(svc.Export(ctx, db, a.ResourceID()))
		wire := WireRoundTrip(env)
		body := MustSucceed(wire.Decode[map[string]any]())
		Expect(body).ToNot(HaveKey("reads"))
		Expect(body).ToNot(HaveKey("writes"))
	})

	It("Should refuse an action that sets a list", func(ctx SpecContext) {
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_in * 2.0 -> ck_out"),
		)
		Expect(dispatch(ctx, a.Base().Key, "ck", []arc.Action{
			arc.NewSetAction(arc.SetPayload{
				Path:  []string{"reads"},
				Value: keys(other),
			}),
		})).To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`[reads]: the path names no editable field`)),
		))
	})

	It("Should name the channel of a graph node as used even when the graph does not "+
		"compile", func(ctx SpecContext) {
		g := graph.Graph{
			Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
			Inputs: map[string]msgpack.EncodedJSON{
				"source": {"type": "on", "channel": float64(in.Key())},
				"sink":   {"type": "write", "channel": float64(other.Key())},
			},
		}
		a := createArc(ctx, arc.TypeAutomation, arc.Base{
			Name:   "ck_g",
			Source: arc.Source{Variant: arc.GraphSource{Graph: g}},
		})
		Expect(uses(ctx, in)).To(ContainElement(arcTarget(a.Base().Key)))
		Expect(uses(ctx, other)).To(ContainElement(arcTarget(a.Base().Key)))
		held := MustSucceed(channelSvc.Uses(ctx, db, keys(in, other)))
		Expect(
			held[0],
		).To(ContainElement(HaveField("Direction", channel.DirectionRead)))
		Expect(
			held[1],
		).To(ContainElement(HaveField("Direction", channel.DirectionWrite)))
	})

	It("Should name an Arc and its task as uses of a channel and keep both after the "+
		"channel is deleted", func(ctx SpecContext) {
		ch := channel.Channel{
			Handle:   "ck_gone",
			Virtual:  true,
			DataType: telem.Float64T,
		}
		channeltestutil.Create(ctx, db, channelSvc, &ch)
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_gone * 2.0 -> ck_out"),
		)
		Eventually(lists(ctx, a.Base().Key)).
			Should(Equal([2][]channel.Key{keys(ch), keys(out)}))
		key := deploy(ctx, a.Base().Key)
		run(ctx, key)
		drifted := gorp.NewTarget(arc.DriftTable, key)
		Eventually(func() []gorp.Target { return uses(ctx, ch) }).
			Should(ConsistOf(arcTarget(a.Base().Key), drifted))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(uses(ctx, ch)).To(ConsistOf(arcTarget(a.Base().Key), drifted))
	})

	It("Should hold the channel that the Driver's program reads after the channel is "+
		"made again under its name and the Core restarts", func(ctx SpecContext) {
		gone := channel.Channel{Handle: "ck_again", DataType: telem.Float64T}
		gone.Virtual = true
		channeltestutil.Create(ctx, db, channelSvc, &gone)
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_again * 2.0 -> ck_out"),
		)
		key := a.Base().Key
		deploy(ctx, key)
		Expect(deployed(ctx, key)()).To(Equal([2][]channel.Key{keys(gone), keys(out)}))
		again := channel.Channel{Handle: "ck_again", DataType: telem.Float64T}
		again.Virtual = true
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			if err := w.Delete(ctx, gone.Key(), false); err != nil {
				return err
			}
			return w.Create(ctx, &again)
		})).To(Succeed())
		// A Core start configures the task again, which takes the program again.
		MustSucceed(svc.DeployProgram(ctx, key, testRack.Key))
		Expect(deployed(ctx, key)()).To(Equal([2][]channel.Key{keys(again), keys(out)}))
	})

	It("Should keep the deployed lists while edits change the Arc's lists, and take "+
		"the new lists at the next deploy", func(ctx SpecContext) {
		a := createArc(
			ctx,
			arc.TypeAutomation,
			textBase("ck_a", "ck_in * 2.0 -> ck_out"),
		)
		first := [2][]channel.Key{keys(in), keys(out)}
		Eventually(lists(ctx, a.Base().Key)).Should(Equal(first))
		key := deploy(ctx, a.Base().Key)
		run(ctx, key)
		Expect(deployed(ctx, a.Base().Key)()).To(Equal(first))
		overwrite(ctx, a.Base().Key, "ck_other * 2.0 -> ck_out")
		second := [2][]channel.Key{keys(other), keys(out)}
		Eventually(lists(ctx, a.Base().Key)).Should(Equal(second))
		Expect(deployed(ctx, a.Base().Key)()).To(Equal(first))
		drifted := gorp.NewTarget(arc.DriftTable, key)
		Expect(uses(ctx, in)).To(ContainElement(drifted))
		Expect(uses(ctx, other)).ToNot(ContainElement(drifted))
		Expect(deploy(ctx, a.Base().Key)).To(Equal(key))
		Expect(deployed(ctx, a.Base().Key)()).To(Equal(second))
		Expect(uses(ctx, in)).ToNot(ContainElement(drifted))
		Expect(uses(ctx, other)).To(ContainElement(drifted))
	})

	DescribeTable("Should build an automation that stops reading a kept channel in a "+
		"folder and imports a module that reads the channel of its name that is not in a "+
		"folder",
		func(ctx SpecContext, p string, calls bool) {
			top := newChannel(ctx, p+"_pt")
			plant := MustSucceed(
				groupSvc.CreateOrRetrieve(ctx, p+"_plant", resource.TypeChannel),
			)
			held := channel.Channel{
				Handle:   p + "_pt",
				Virtual:  true,
				DataType: telem.Float64T,
				Group:    &plant.Key,
			}
			channeltestutil.Create(ctx, db, channelSvc, &held)
			m := createArc(ctx, arc.TypeModule, textBase(
				p+"_pumps",
				"export func f() f64 { return "+p+"_pt }",
			))
			Eventually(lists(ctx, m.Base().Key)).
				Should(Equal([2][]channel.Key{keys(top), nil}))
			a := createArc(ctx, arc.TypeAutomation, textBase(
				p+"_reader",
				"func g() {t u8} f64 { return "+p+"_plant."+p+"_pt }",
			))
			Eventually(lists(ctx, a.Base().Key)).
				Should(Equal([2][]channel.Key{keys(held), nil}))
			read := "1.0"
			if calls {
				read = p + "_pumps.f()"
			}
			overwrite(
				ctx,
				a.Base().Key,
				"import "+p+"_pumps\n\nfunc g() {t u8} f64 { return "+read+" }",
			)
			MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			Eventually(lists(ctx, a.Base().Key)).
				Should(Equal([2][]channel.Key{keys(top), nil}))
		},
		Entry("that it calls", "kc", true),
		Entry("that it does not call", "kn", false),
	)

	It("Should refuse an automation whose bare name moves to the channel that is not "+
		"in a folder while a module that it imports reads the kept channel by its path",
		func(ctx SpecContext) {
			newChannel(ctx, "cm_pt")
			plant := MustSucceed(
				groupSvc.CreateOrRetrieve(ctx, "cm_plant", resource.TypeChannel),
			)
			held := channel.Channel{
				Handle:   "cm_pt",
				Virtual:  true,
				DataType: telem.Float64T,
				Group:    &plant.Key,
			}
			channeltestutil.Create(ctx, db, channelSvc, &held)
			m := createArc(ctx, arc.TypeModule, textBase(
				"cm_pumps",
				"export func f() f64 { return cm_plant.cm_pt }",
			))
			want := [2][]channel.Key{keys(held), nil}
			Eventually(lists(ctx, m.Base().Key)).Should(Equal(want))
			a := createArc(ctx, arc.TypeAutomation, textBase(
				"cm_reader",
				"func g() {t u8} f64 { return cm_plant.cm_pt }",
			))
			Eventually(lists(ctx, a.Base().Key)).Should(Equal(want))
			overwrite(
				ctx,
				a.Base().Key,
				"import cm_pumps\n\nfunc g() {t u8} f64 { return cm_pt + cm_pumps.f() }",
			)
			Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().To(MatchError(
				ContainSubstring(`"cm_pt" now reads a channel that is not in a folder`),
			))
			Expect(lists(ctx, a.Base().Key)()).To(Equal(want))
		},
	)
})
