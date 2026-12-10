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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: compiler slots in the channel lists",
	Ordered,
	ContinueOnFailure,
	func() {
		var free, low, sink, calc, src channel.Channel
		create := func(ctx SpecContext, t arc.Type, raw string) arc.Key {
			GinkgoHelper()
			a := newArc(t, arc.Base{
				Name:   "sk_arc",
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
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
		stored := func(ctx SpecContext, key arc.Key) arc.Arc {
			GinkgoHelper()
			var a arc.Arc
			Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
				To(Succeed())
			return a
		}
		lists := func(ctx SpecContext, key arc.Key) func() [2][]channel.Key {
			return func() [2][]channel.Key {
				b := stored(ctx, key).Base()
				return [2][]channel.Key{b.Reads, b.Writes}
			}
		}
		deployed := func(ctx SpecContext, key arc.Key) func() [2][]channel.Key {
			return func() [2][]channel.Key {
				rec := MustSucceed(svc.RetrieveDrift(ctx, db, key))[key]
				return [2][]channel.Key{rec.Reads, rec.Writes}
			}
		}
		deploy := func(ctx SpecContext, key arc.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).
					UpdateTask(ctx, key, arc.TaskUpdate{Rack: new(testRack.Key)})
				return err
			})).To(Succeed())
			MustSucceed(svc.DeployProgram(ctx, key, testRack.Key))
		}
		listed := func(chs ...*channel.Channel) []channel.Key {
			if len(chs) == 0 {
				return nil
			}
			keys := make([]channel.Key, len(chs))
			for i, ch := range chs {
				keys[i] = ch.Key()
			}
			return keys
		}
		// counter returns a text whose function writes through channel parameters with
		// the slots 0 to slot, called when trigger passes 25 with each bound to target.
		counter := func(trigger, target string, slot int) string {
			params := make([]string, slot+1)
			args := make([]string, slot+1)
			writes := make([]string, slot+1)
			for i := range params {
				params[i] = fmt.Sprintf("t%d chan f64", i)
				args[i] = fmt.Sprintf("t%d=%s", i, target)
				writes[i] = fmt.Sprintf("\tt%d = 1.0\n", i)
			}
			return fmt.Sprintf(`func count(%s) {
%s}
%s => main
sequence main {
	%s > 25.0 => count(%s)
}`,
				strings.Join(params, ", "),
				strings.Join(writes, ""),
				trigger,
				trigger,
				strings.Join(args, ", "),
			)
		}

		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			free = channel.Channel{
				Name:        "sk_free",
				Virtual:     true,
				Leaseholder: node.KeyFree,
				DataType:    telem.Float64T,
			}
			low = channel.Channel{
				Name:     "sk_low",
				Virtual:  true,
				DataType: telem.Float64T,
			}
			sink = channel.Channel{
				Name:     "sk_sink",
				Virtual:  true,
				DataType: telem.Float64T,
			}
			src = channel.Channel{
				Name:     "sk_src",
				Virtual:  true,
				DataType: telem.Float64T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				for _, ch := range []*channel.Channel{&free, &low, &sink, &src} {
					if err := channelSvc.NewWriter(tx).Create(ctx, ch); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
				DB:      db,
				Channel: channelSvc,
				Framer:  framerSvc,
				Status:  statusSvc,
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				created, err := calcSvc.NewWriter(tx).CreateOutput(
					ctx,
					&calculation.Calculation{
						Expression: "total $= 0.0\ntotal = total + sk_low\n" +
							"return total",
					},
					channel.Channel{Name: "sk_calc"},
				)
				if err != nil {
					return err
				}
				calc = created[0]
				return nil
			})).To(Succeed())
			Expect(free.Key().Lease()).To(Equal(node.KeyFree))
		})

		It("Should list a free channel that is the only channel of an automation", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, counter("sk_free", "sk_free", 0))
			want := [2][]channel.Key{listed(&free), listed(&free)}
			Eventually(lists(ctx, key)).Should(Equal(want))
			deploy(ctx, key)
			Eventually(deployed(ctx, key)).Should(Equal(want))
		})

		It("Should list a channel whose low bits are the slot of a channel parameter",
			func(ctx SpecContext) {
				slot := int(low.Key().LocalKey())
				key := create(
					ctx,
					arc.TypeAutomation,
					counter("sk_low", "sk_sink", slot),
				)
				fns := MustSucceed(svc.CompileProgram(ctx, key)).Program.Functions
				Expect(MustBeOk(fns.Find("count"))).To(HaveField(
					"Channels.Write",
					HaveKey(uint32(slot)),
				))
				want := [2][]channel.Key{listed(&low), listed(&sink)}
				Eventually(lists(ctx, key)).Should(Equal(want))
				deploy(ctx, key)
				Eventually(deployed(ctx, key)).Should(Equal(want))
			},
		)

		DescribeTable(
			"Should list the channel bound to a parameter that a function reads",
			func(ctx SpecContext, raw, fn string, reads, writes []*channel.Channel) {
				key := create(ctx, arc.TypeAutomation, raw)
				fns := MustSucceed(svc.CompileProgram(ctx, key)).Program.Functions
				Expect(MustBeOk(fns.Find(fn))).
					To(HaveField("Channels.Read", HaveKey(uint32(0))))
				want := [2][]channel.Key{listed(reads...), listed(writes...)}
				Eventually(lists(ctx, key)).Should(Equal(want))
				deploy(ctx, key)
				Eventually(deployed(ctx, key)).Should(Equal(want))
			},
			Entry(
				"a parameter read beside a parameter written",
				`func copy(src chan f64, dst chan f64) {
	dst = src
}
sk_low => main
sequence main {
	stage first {
		sk_low > 25.0 => copy(src=sk_src, dst=sk_sink)
	}
}`,
				"copy",
				[]*channel.Channel{&low, &src},
				[]*channel.Channel{&sink},
			),
			Entry(
				"a parameter both read and written",
				`func bump(c chan f64) {
	c = c + 1.0
}
sk_low => main
sequence main {
	stage first {
		sk_low > 25.0 => bump(c=sk_sink)
	}
}`,
				"bump",
				[]*channel.Channel{&low, &sink},
				[]*channel.Channel{&sink},
			),
			Entry(
				"a parameter read in a function that writes a channel by name",
				`func high(sensor chan f64) {
	if sensor > 1.0 {
		sk_sink = 1.0
	}
}
sk_low => main
sequence main {
	stage first {
		sk_low > 25.0 => high(sensor=sk_src)
	}
}`,
				"high",
				[]*channel.Channel{&low, &src},
				[]*channel.Channel{&sink},
			),
			Entry(
				"a parameter that a function passes to a function that reads it",
				`func inner(c chan f64) f64 {
	return c
}
func outer(d chan f64, e chan f64) {
	e = inner(d)
}
sk_low => main
sequence main {
	stage first {
		sk_low > 25.0 => outer(d=sk_src, e=sk_sink)
	}
}`,
				"inner",
				[]*channel.Channel{&low, &src},
				[]*channel.Channel{&sink},
			),
			Entry(
				"a parameter read in a function of a flow",
				`func pass(src chan f64) {v f64} f64 {
	return v + src
}
sk_low -> pass(src=sk_src) -> sk_sink`,
				"pass",
				[]*channel.Channel{&low, &src},
				[]*channel.Channel{&sink},
			),
		)

		It("Should list the calculated channel that an automation reads", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, counter("sk_calc", "sk_sink", 0))
			want := [2][]channel.Key{listed(&calc), listed(&sink)}
			Eventually(lists(ctx, key)).Should(Equal(want))
			deploy(ctx, key)
			Eventually(deployed(ctx, key)).Should(Equal(want))
		})

		It("Should list the channel that a module's function reads beside a channel "+
			"parameter", func(ctx SpecContext) {
			key := create(ctx, arc.TypeModule, "func count(target chan f64) {\n"+
				"\ttarget = sk_low\n}")
			Eventually(
				lists(ctx, key),
			).Should(Equal([2][]channel.Key{listed(&low), nil}))
		})

		It(
			"Should fill the lists at a Core start of an Arc whose lists a compile "+
				"with a slot left empty",
			func(ctx SpecContext) {
				key := create(ctx, arc.TypeAutomation, counter("sk_low", "sk_sink", 0))
				want := [2][]channel.Key{listed(&low), listed(&sink)}
				Eventually(lists(ctx, key)).Should(Equal(want))
				a := stored(ctx, key)
				b := a.Base()
				b.Reads, b.Writes = nil, nil
				a.SetBase(b)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return gorp.WrapWriter[arc.Key, arc.Arc](tx).Set(ctx, a)
				})).To(Succeed())
				Expect(lists(ctx, key)()).To(Equal([2][]channel.Key{nil, nil}))
				started := MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
					DB:               db,
					Table:            arcTable,
					Channel:          channelSvc,
					Group:            groupSvc,
					Task:             taskSvc,
					MatchTasks:       arcTaskSvc.MatchArcs,
					Status:           statusSvc,
					ImEx:             imex.NewService(),
					TaskSyncDebounce: 5 * telem.Millisecond,
				}))
				Expect(started.FillLists(ctx)).To(Succeed())
				Eventually(lists(ctx, key)).Should(Equal(want))
			},
		)

		It("Should replace a slot key that the stored lists hold at a deploy", func(
			ctx SpecContext,
		) {
			key := create(ctx, arc.TypeAutomation, counter("sk_low", "sk_sink", 0))
			want := [2][]channel.Key{listed(&low), listed(&sink)}
			Eventually(lists(ctx, key)).Should(Equal(want))
			a := stored(ctx, key)
			b := a.Base()
			b.Writes = []channel.Key{0}
			a.SetBase(b)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[arc.Key, arc.Arc](tx).Set(ctx, a)
			})).To(Succeed())
			deploy(ctx, key)
			Expect(lists(ctx, key)()).To(Equal(want))
			Eventually(deployed(ctx, key)).Should(Equal(want))
		})
	},
)
