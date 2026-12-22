// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Groups", func() {
	create := func(ctx context.Context, ch *channel.Channel) {
		GinkgoHelper()
		ch.Name += "_" + uuid.New().String()[:8]
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())
	}
	newIndex := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:     "group_time",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}
		create(ctx, &idx)
		return idx
	}
	newData := func(ctx context.Context, idx channel.Channel) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:       "group_out",
			LocalIndex: idx.LocalKey,
			DataType:   telem.Uint8T,
		}
		create(ctx, &ch)
		return ch
	}
	newUnindexed := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: "group_free", DataType: telem.Uint8T}
		create(ctx, &ch)
		return ch
	}
	newVirtual := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: "group_src", Virtual: true, DataType: telem.Uint8T}
		create(ctx, &ch)
		return ch
	}
	// start runs the program raw, with each name of names replaced by its channel, in
	// a task that stops on cleanup.
	start := func(ctx context.Context, raw string, names map[string]channel.Channel) {
		GinkgoHelper()
		pairs := make([]string, 0, 2*len(names))
		for name, ch := range names {
			pairs = append(pairs, name, ch.Name)
		}
		prog := arc.Text{Raw: strings.NewReplacer(pairs...).Replace(raw)}
		factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
			DB:      db,
			Channel: channelSvc,
			Framer:  framerSvc,
			Control: controlSvc,
			Status:  statusSvc,
			Ranger:  rangerSvc,
			GetProgram: func(
				ctx context.Context,
				key uuid.UUID,
				_ rack.Key,
			) (svcarc.AutomationArc, error) {
				root := symbol.NewRoot(
					resolver.New(channelSvc, db),
					slices.Concat(stl.NewSymbols(), arcstatus.NewSymbols()),
				)
				module, err := arc.CompileText(ctx, prog, root)
				if err != nil {
					return svcarc.AutomationArc{}, err
				}
				return svcarc.AutomationArc{
					Key:     key,
					Name:    "group-arc",
					Source:  svcarc.Source{Variant: svcarc.TextSource{Text: prog}},
					Program: &module,
				}, nil
			},
		}))
		var cfg map[string]any
		Expect(json.Unmarshal(
			MustSucceed(
				json.Marshal(defaults.Fill(arctask.Config{ArcKey: uuid.New()})),
			),
			&cfg,
		)).To(Succeed())
		svcTask := task.Task{
			Key:    uuid.New(),
			Name:   "group-task",
			Type:   arctask.Type,
			Rack:   new(testRack),
			Config: cfg,
		}
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&svcTask).Exec(ctx, db)).
			To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskSvc.NewWriter(tx).Delete(ctx, svcTask.Key, true)
			})).To(Succeed())
		})
		t := MustSucceed(factory.ConfigureTask(ctx, svcTask, "cmd-1"))
		Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
	}
	write := func(ctx context.Context, ch channel.Channel, v uint8) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           []channel.Key{ch.Key()},
			Start:          telem.Now(),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(v)))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}
	// stored returns the number of stored samples of each of keys.
	stored := func(ctx context.Context, keys ...channel.Key) map[channel.Key]int64 {
		GinkgoHelper()
		iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   keys,
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(iter.Close()).To(Succeed()) }()
		counts := make(map[channel.Key]int64, len(keys))
		if !iter.SeekFirst() {
			return counts
		}
		for iter.Next(iterator.AutoSpan) {
			for _, key := range keys {
				counts[key] += iter.Value().Get(key).Len()
			}
		}
		return counts
	}

	It("Should store one time for two outputs on one index", func(ctx SpecContext) {
		idx := newIndex(ctx)
		a, b, src := newData(ctx, idx), newData(ctx, idx), newVirtual(ctx)
		start(ctx, "SRC -> A\nSRC -> B\n", map[string]channel.Channel{
			"SRC": src, "A": a, "B": b,
		})
		Eventually(func(g Gomega) {
			write(ctx, src, 7)
			counts := stored(ctx, idx.Key(), a.Key(), b.Key())
			g.Expect(counts[a.Key()]).To(BeNumerically(">", 0))
			g.Expect(counts[b.Key()]).To(Equal(counts[a.Key()]))
			g.Expect(counts[idx.Key()]).To(Equal(counts[a.Key()]))
		}).Should(Succeed())
	})

	It("Should store outputs with no index channel that the program always writes "+
		"together on one clock that the writer picks", func(ctx SpecContext) {
		a, b, src := newUnindexed(ctx), newUnindexed(ctx), newVirtual(ctx)
		start(ctx, "v := SRC * 2\nv -> A\nv -> B\n", map[string]channel.Channel{
			"SRC": src, "A": a, "B": b,
		})
		Eventually(func(g Gomega) {
			write(ctx, src, 7)
			fr := MustSucceed(storageTS.Read(
				ctx,
				telem.TimeRangeMax,
				uint32(a.Key()),
				uint32(b.Key()),
			))
			aSeries, bSeries := fr.Get(uint32(a.Key())), fr.Get(uint32(b.Key()))
			g.Expect(aSeries.Len()).To(BeNumerically(">", 0))
			g.Expect(bSeries.Len()).To(Equal(aSeries.Len()))
			clock := aSeries.Series[0].Clock
			g.Expect(clock).ToNot(BeZero())
			g.Expect(clock).ToNot(Equal(uint32(a.Key())))
			g.Expect(bSeries.Series[0].Clock).To(Equal(clock))
		}).Should(Succeed())
	})

	It("Should give outputs with no index channel that are written apart their own "+
		"clocks", func(ctx SpecContext) {
		a, b := newUnindexed(ctx), newUnindexed(ctx)
		srcA, srcB := newVirtual(ctx), newVirtual(ctx)
		start(ctx, "SRC_A -> A\nSRC_B -> B\n", map[string]channel.Channel{
			"SRC_A": srcA, "SRC_B": srcB, "A": a, "B": b,
		})
		var clockA uint32
		Eventually(func(g Gomega) {
			write(ctx, srcA, 7)
			fr := MustSucceed(storageTS.Read(ctx, telem.TimeRangeMax, uint32(a.Key())))
			series := fr.Get(uint32(a.Key()))
			g.Expect(series.Len()).To(BeNumerically(">", 0))
			clockA = series.Series[0].Clock
		}).Should(Succeed())
		fr := MustSucceed(storageTS.Read(ctx, telem.TimeRangeMax, uint32(b.Key())))
		Expect(fr.Get(uint32(b.Key())).Len()).To(BeZero())
		Eventually(func(g Gomega) {
			write(ctx, srcB, 8)
			fr := MustSucceed(storageTS.Read(ctx, telem.TimeRangeMax, uint32(b.Key())))
			series := fr.Get(uint32(b.Key()))
			g.Expect(series.Len()).To(BeNumerically(">", 0))
			g.Expect(series.Series[0].Clock).ToNot(BeZero())
			g.Expect(series.Series[0].Clock).ToNot(Equal(clockA))
		}).Should(Succeed())
	})

	It("Should store an output on an index beside outputs with no index channel", func(
		ctx SpecContext,
	) {
		idx := newIndex(ctx)
		out, a := newData(ctx, idx), newUnindexed(ctx)
		srcOut, srcA := newVirtual(ctx), newVirtual(ctx)
		start(ctx, "SRC_OUT -> OUT\nSRC_A -> A\n", map[string]channel.Channel{
			"SRC_OUT": srcOut, "SRC_A": srcA, "OUT": out, "A": a,
		})
		Eventually(func(g Gomega) {
			write(ctx, srcOut, 7)
			counts := stored(ctx, idx.Key(), out.Key())
			g.Expect(counts[out.Key()]).To(BeNumerically(">", 0))
			g.Expect(counts[idx.Key()]).To(Equal(counts[out.Key()]))
		}).Should(Succeed())
		fr := MustSucceed(storageTS.Read(ctx, telem.TimeRangeMax, uint32(a.Key())))
		Expect(fr.Get(uint32(a.Key())).Len()).To(BeZero())
	})

	It("Should store a stored output beside a virtual output", func(ctx SpecContext) {
		idx := newIndex(ctx)
		out, v, src := newData(ctx, idx), newVirtual(ctx), newVirtual(ctx)
		start(ctx, "SRC -> OUT\nSRC -> V\n", map[string]channel.Channel{
			"SRC": src, "OUT": out, "V": v,
		})
		Eventually(func(g Gomega) {
			write(ctx, src, 7)
			counts := stored(ctx, idx.Key(), out.Key())
			g.Expect(counts[out.Key()]).To(BeNumerically(">", 0))
			g.Expect(counts[idx.Key()]).To(Equal(counts[out.Key()]))
		}).Should(Succeed())
	})

	DescribeTable(
		"Should hold the index of an output with the authority it has on main",
		func(ctx SpecContext, raw string, held control.Authority) {
			idx := newIndex(ctx)
			out := newData(ctx, idx)
			start(ctx, raw, map[string]channel.Channel{"OUT": out})
			Eventually(func(g Gomega) {
				g.Expect(stored(ctx, out.Key())[out.Key()]).To(BeNumerically(">", 0))
			}).Should(Succeed())
			// writes reports whether a writer at a can write the index alone.
			writes := func(a control.Authority) bool {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{idx.Key()},
					Start:          telem.Now(),
					Authorities:    []control.Authority{a},
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				ok := MustSucceed(
					w.Write(frame.NewUnary(idx.Key(), telem.NewSeriesV(telem.Now()))),
				)
				Expect(w.Close()).To(Succeed())
				return ok
			}
			Expect(writes(held - 1)).To(BeFalse())
		},
		Entry(
			"the default authority",
			"authority 200\nfunc output() {\n    OUT = 1\n}\n"+
				"interval(period=20ms) -> output()\n",
			control.Authority(200),
		),
		Entry(
			"an authority entry for the output",
			"authority (100 OUT 200)\nfunc output() {\n    OUT = 1\n}\n"+
				"interval(period=20ms) -> output()\n",
			control.Authority(100),
		),
	)
})
