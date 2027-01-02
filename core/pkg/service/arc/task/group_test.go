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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Groups", func() {
	create := func(ctx context.Context, ch *channel.Channel) {
		GinkgoHelper()
		ch.Handle += "_" + uuid.New().String()[:8]
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())
	}
	newStored := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Handle: "group_out", DataType: telem.Uint8T}
		create(ctx, &ch)
		return ch
	}
	newVirtual := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:   "group_src",
			Virtual:  true,
			DataType: telem.Uint8T,
		}
		create(ctx, &ch)
		return ch
	}
	// start runs the program raw, with each name of names replaced by its channel, in
	// a task that stops on cleanup.
	start := func(ctx context.Context, raw string, names map[string]channel.Channel) {
		GinkgoHelper()
		pairs := make([]string, 0, 2*len(names))
		for name, ch := range names {
			pairs = append(pairs, name, ch.Handle)
		}
		prog := arc.Text{Raw: strings.NewReplacer(pairs...).Replace(raw)}
		factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
			DB:      db,
			Channel: channelSvc,
			Framer:  framerSvc,
			Status:  statusSvc,
			Ranger:  rangerSvc,
			GetProgram: func(
				ctx context.Context,
				key uuid.UUID,
				_ rack.Key,
			) (svcarc.AutomationArc, error) {
				root := symbol.NewRoot(
					resolver.New(channelSvc, db, nil),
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
	It(
		"Should store outputs that the program always writes together on one clock that "+
			"the writer picks",
		func(ctx SpecContext) {
			a, b, src := newStored(ctx), newStored(ctx), newVirtual(ctx)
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
		},
	)

	It(
		"Should give outputs that are written apart their own clocks",
		func(ctx SpecContext) {
			a, b := newStored(ctx), newStored(ctx)
			srcA, srcB := newVirtual(ctx), newVirtual(ctx)
			start(ctx, "SRC_A -> A\nSRC_B -> B\n", map[string]channel.Channel{
				"SRC_A": srcA, "SRC_B": srcB, "A": a, "B": b,
			})
			var clockA uint32
			Eventually(func(g Gomega) {
				write(ctx, srcA, 7)
				fr := MustSucceed(
					storageTS.Read(ctx, telem.TimeRangeMax, uint32(a.Key())),
				)
				series := fr.Get(uint32(a.Key()))
				g.Expect(series.Len()).To(BeNumerically(">", 0))
				clockA = series.Series[0].Clock
			}).Should(Succeed())
			fr := MustSucceed(storageTS.Read(ctx, telem.TimeRangeMax, uint32(b.Key())))
			Expect(fr.Get(uint32(b.Key())).Len()).To(BeZero())
			Eventually(func(g Gomega) {
				write(ctx, srcB, 8)
				fr := MustSucceed(
					storageTS.Read(ctx, telem.TimeRangeMax, uint32(b.Key())),
				)
				series := fr.Get(uint32(b.Key()))
				g.Expect(series.Len()).To(BeNumerically(">", 0))
				g.Expect(series.Series[0].Clock).ToNot(BeZero())
				g.Expect(series.Series[0].Clock).ToNot(Equal(clockA))
			}).Should(Succeed())
		},
	)

	It("Should store a stored output beside a virtual output", func(ctx SpecContext) {
		out, v, src := newStored(ctx), newVirtual(ctx), newVirtual(ctx)
		start(ctx, "SRC -> OUT\nSRC -> V\n", map[string]channel.Channel{
			"SRC": src, "OUT": out, "V": v,
		})
		Eventually(func(g Gomega) {
			write(ctx, src, 7)
			fr := MustSucceed(
				storageTS.Read(ctx, telem.TimeRangeMax, uint32(out.Key())),
			)
			g.Expect(fr.Get(uint32(out.Key())).Len()).To(BeNumerically(">", 0))
		}).Should(Succeed())
	})
})
