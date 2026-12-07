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
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Compile keys check 5", Ordered, ContinueOnFailure, func() {
	var in, ctl, out channel.Channel
	createGraph := func(ctx SpecContext, name string, source, sink any) arc.Key {
		GinkgoHelper()
		a := newAutomation(arc.Base{
			Name: name,
			Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
				Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
				Edges: graph.Edges{{
					Key:    "edge",
					Source: ir.Handle{Node: "source", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
				}},
				Inputs: map[string]msgpack.EncodedJSON{
					"source": {"type": "on", "channel": source},
					"sink":   {"type": "write", "channel": sink},
				},
			}}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		key := a.Base().Key
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		return key
	}
	// createText creates a text Arc named name with raw, and waits until its lists hold
	// reads and writes.
	createText := func(
		ctx SpecContext,
		name, raw string,
		reads, writes []channel.Key,
	) arc.Key {
		GinkgoHelper()
		b := textArc(raw)
		b.Name = name
		a := newAutomation(b)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		key := a.Base().Key
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		Eventually(func(g Gomega) {
			var stored arc.Arc
			g.Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			g.Expect(stored.Base().Reads).To(Equal(reads))
			g.Expect(stored.Base().Writes).To(Equal(writes))
		}).WithTimeout(10 * time.Second).Should(Succeed())
		return key
	}
	digits := func(ch channel.Channel) string {
		return strconv.FormatUint(uint64(ch.Key()), 10)
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		chs := []*channel.Channel{
			{Name: "kc5_in", Virtual: true, DataType: telem.Float64T},
			{Name: "kc5_ctl", Virtual: true, DataType: telem.Float64T},
			{Name: "kc5_out", Virtual: true, DataType: telem.Float64T},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			for _, ch := range chs {
				if err := w.Create(ctx, ch); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		in, ctl, out = *chs[0], *chs[1], *chs[2]
	})

	It("Should name no use of the channel that a graph node holds as digit text", func(
		ctx SpecContext,
	) {
		key := createGraph(ctx, "kc5_refs", digits(in), float64(out.Key()))
		held := MustSucceed(channelSvc.Uses(ctx, db, []channel.Key{in.Key()}))
		holders := make([]gorp.Target, len(held[0]))
		for i, u := range held[0] {
			holders[i] = u.Holder
		}
		Expect(holders).
			ToNot(ContainElement(gorp.NewTarget(string(resource.TypeArc), key)))
	})

	It("Should leave a node's digit text in place when the upgrade clears the "+
		"channels the Core never issued", func(ctx SpecContext) {
		key := createGraph(ctx, "kc5_clear", digits(in), float64(ctl.Key()))
		unissued := set.New(gorp.FormatKey(in.Key()), gorp.FormatKey(ctl.Key()))
		migration := svc.DanglingMigration(
			"kc5_clear",
			func(t gorp.Target) (bool, error) { return !unissued.Contains(t.Key), nil },
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return migration.Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		src, ok := a.Base().Source.Variant.(arc.GraphSource)
		Expect(ok).To(BeTrue())
		Expect(src.Graph.Inputs["source"]["channel"]).To(Equal(digits(in)))
		// The control: the clear removes a number input of an unissued channel.
		Expect(src.Graph.Inputs["sink"]).ToNot(HaveKey("channel"))
	})

	It("Should clear the read node and the write node of a channel that a graph "+
		"reads and writes when the upgrade clears it", func(ctx SpecContext) {
		key := createGraph(ctx, "kc5_both", float64(ctl.Key()), float64(ctl.Key()))
		migration := svc.DanglingMigration(
			"kc5_both",
			func(t gorp.Target) (bool, error) {
				return t.Key != gorp.FormatKey(ctl.Key()), nil
			},
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return migration.Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		src, ok := a.Base().Source.Variant.(arc.GraphSource)
		Expect(ok).To(BeTrue())
		Expect(src.Graph.Inputs["source"]).ToNot(HaveKey("channel"))
		Expect(src.Graph.Inputs["sink"]).ToNot(HaveKey("channel"))
	})

	It("Should keep the key on the read node and the write node of a channel that a "+
		"graph reads and writes when the channel is deleted", func(ctx SpecContext) {
		gone := channel.Channel{
			Name:     "kc5_gone",
			Virtual:  true,
			DataType: telem.Float64T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &gone)
		})).To(Succeed())
		key := createGraph(ctx, "kc5_gone", float64(gone.Key()), float64(gone.Key()))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, gone.Key(), false)
		})).To(Succeed())
		inputs := func(g Gomega) map[string]msgpack.EncodedJSON {
			var a arc.Arc
			g.Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			src, ok := a.Base().Source.Variant.(arc.GraphSource)
			g.Expect(ok).To(BeTrue())
			return src.Graph.Inputs
		}
		holds := HaveKeyWithValue("channel", BeNumerically("==", gone.Key()))
		Consistently(inputs).WithTimeout(300 * time.Millisecond).Should(SatisfyAll(
			HaveKeyWithValue("source", holds),
			HaveKeyWithValue("sink", holds),
		))
	})

	It("Should keep a deleted channel in the writes list of a text Arc", func(
		ctx SpecContext,
	) {
		w := channel.Channel{Name: "kc5_w", Virtual: true, DataType: telem.Float64T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &w)
		})).To(Succeed())
		key := createText(
			ctx,
			"kc5_w",
			"kc5_in * 2.0 -> kc5_w",
			[]channel.Key{in.Key()},
			[]channel.Key{w.Key()},
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, w.Key(), false)
		})).To(Succeed())
		Consistently(func(g Gomega) []channel.Key {
			var stored arc.Arc
			g.Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			return stored.Base().Writes
		}).WithTimeout(500 * time.Millisecond).Should(Equal([]channel.Key{w.Key()}))
	})

	It("Should drop a channel the Core never issued from the writes list of a text "+
		"Arc when the upgrade clears it", func(ctx SpecContext) {
		key := createText(
			ctx,
			"kc5_text_clear",
			"kc5_in * 2.0 -> kc5_out",
			[]channel.Key{in.Key()},
			[]channel.Key{out.Key()},
		)
		migration := svc.DanglingMigration(
			"kc5_text_clear",
			func(t gorp.Target) (bool, error) {
				return t.Key != gorp.FormatKey(out.Key()), nil
			},
		)
		var cleared arc.Arc
		// A compile after the commit binds the text again, so the Arc is read in the
		// transaction of the clear.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := migration.Run(ctx, tx, alamos.Instrumentation{}); err != nil {
				return err
			}
			return svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&cleared).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(cleared.Base().Reads).To(Equal([]channel.Key{in.Key()}))
		Expect(cleared.Base().Writes).To(BeEmpty())
	})
})
