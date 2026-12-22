// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Calculation heal breaker", Ordered, ContinueOnFailure, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	createIn := func(
		ctx SpecContext,
		g group.Group,
		name string,
		dt telem.DataType,
	) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: dt, Virtual: true, Group: &g.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	del := func(ctx SpecContext, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, key, false)
		})).To(Succeed())
	}
	// createOutput creates c with an output named name in the folder g, and returns the
	// output.
	createOutput := func(
		ctx SpecContext,
		c *calculation.Calculation,
		name string,
		g group.Group,
	) (channel.Channel, error) {
		var created []channel.Channel
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			var err error
			created, err = layer.Calculation.NewWriter(tx).
				CreateOutput(ctx, c, channel.Channel{Name: name, Group: &g.Key})
			return err
		})
		if err != nil {
			return channel.Channel{}, err
		}
		return created[0], nil
	}
	// path returns the name by which a calculation reads ch in the folder g.
	path := func(g group.Group, ch channel.Channel) string {
		return g.Name + "." + ch.Name
	}
	stored := func(ctx SpecContext, key calculation.Key) calculation.Calculation {
		GinkgoHelper()
		var c calculation.Calculation
		Expect(layer.Calculation.NewRetrieve().
			Where(calculation.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		return c
	}
	resetOn := func(reset channel.Key) []calculation.Operation {
		return []calculation.Operation{{Variant: calculation.AvgOperation{
			Window: calculation.Window{Reset: &reset},
		}}}
	}
	tombstoned := func(ctx SpecContext, key channel.Key) bool {
		GinkgoHelper()
		var out []channel.Tombstone
		Expect(
			gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Tombstone](), &out).
				Exec(ctx, db),
		).To(Succeed())
		for _, t := range out {
			if t.Key == key {
				return true
			}
		}
		return false
	}
	// failure returns the description of the error status of the calculation with key
	// k, or "" when it has none.
	failure := func(ctx SpecContext, k calculation.Key) func() string {
		return func() string {
			GinkgoHelper()
			var statuses []calculation.Status
			Expect(layer.Status.NewRetrieve[struct{}]().
				Where(status.MatchOwners[struct{}](calculation.ResourceID(k))).
				Entries(&statuses).
				Exec(ctx, db)).To(Succeed())
			for _, s := range statuses {
				if s.Variant == status.VariantError {
					return s.Description
				}
			}
			return ""
		}
	}

	It("Should heal a read again after a first heal made it a type the expression "+
		"refuses", func(ctx SpecContext) {
		g := createFolder(ctx)
		a := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
		c := calculation.Calculation{
			Expression: fmt.Sprintf("return %s * 2", path(g, a)),
		}
		MustSucceed(createOutput(ctx, &c, UniqueChannelName(), g))
		del(ctx, a.Key())
		str := createIn(ctx, g, a.Name, telem.StringT)
		Expect(stored(ctx, c.Key).Reads).To(Equal([]channel.Key{str.Key()}))
		Eventually(failure(ctx, c.Key)).
			WithTimeout(2 * time.Second).
			Should(ContainSubstring("cannot use str"))
		del(ctx, str.Key())
		Expect(tombstoned(ctx, str.Key())).To(BeTrue())
		live := createIn(ctx, g, a.Name, telem.Float32T)
		Expect(stored(ctx, c.Key).Reads).To(Equal([]channel.Key{live.Key()}))
		Eventually(failure(ctx, c.Key)).WithTimeout(2 * time.Second).Should(BeEmpty())
	})

	Describe("A calculation that reads the output of another", func() {
		// chain creates x and y in g, a calculation that writes x * 2 to an output in
		// g, and a calculation that reads that output plus y. It then deletes the first
		// output and y, and returns the output, y, and the reader.
		chain := func(ctx SpecContext, g group.Group) (
			channel.Channel,
			channel.Channel,
			calculation.Calculation,
			channel.Channel,
		) {
			GinkgoHelper()
			x := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			y := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			first := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", path(g, x)),
			}
			out := MustSucceed(createOutput(ctx, &first, UniqueChannelName(), g))
			reader := calculation.Calculation{
				Expression: fmt.Sprintf("return %s + %s", path(g, out), path(g, y)),
			}
			readerOut := MustSucceed(createOutput(ctx, &reader, UniqueChannelName(), g))
			del(ctx, out.Key())
			del(ctx, y.Key())
			Expect(tombstoned(ctx, out.Key())).To(BeTrue())
			Expect(stored(ctx, reader.Key).Reads).To(ConsistOf(out.Key(), y.Key()))
			return out, y, reader, readerOut
		}

		It("Should move the read onto a calculation made at the path of the output",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				out, y, reader, _ := chain(ctx, g)
				x := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				next := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 3", path(g, x)),
				}
				nextOut := MustSucceed(createOutput(ctx, &next, out.Name, g))
				Expect(stored(ctx, reader.Key).Reads).
					To(ConsistOf(nextOut.Key(), y.Key()))
				Eventually(failure(ctx, reader.Key)).
					WithTimeout(2 * time.Second).
					Should(ContainSubstring(y.Name))
				liveY := createIn(ctx, g, y.Name, telem.Float32T)
				Expect(stored(ctx, reader.Key).Reads).
					To(ConsistOf(nextOut.Key(), liveY.Key()))
				Eventually(failure(ctx, reader.Key)).
					WithTimeout(2 * time.Second).
					Should(BeEmpty())
			})

		It("Should refuse a calculation made at the path of the output that reads "+
			"the reader while the reader does not analyze", func(ctx SpecContext) {
			g := createFolder(ctx)
			out, y, reader, readerOut := chain(ctx, g)
			loop := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 3", path(g, readerOut)),
			}
			Expect(createOutput(ctx, &loop, out.Name, g)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("read each other")),
			))
			Expect(stored(ctx, reader.Key).Reads).To(ConsistOf(out.Key(), y.Key()))
			Expect(tombstoned(ctx, out.Key())).To(BeTrue())
		})
	})

	It("Should refuse a calculation made at the path of a reset that reads the "+
		"calculation while its read is missing", func(ctx SpecContext) {
		g := createFolder(ctx)
		in := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
		reset := createIn(ctx, g, UniqueChannelName(), telem.BooleanT)
		c := calculation.Calculation{
			Expression: fmt.Sprintf("return %s * 2", path(g, in)),
			Operations: resetOn(reset.Key()),
		}
		out := MustSucceed(createOutput(ctx, &c, UniqueChannelName(), g))
		del(ctx, in.Key())
		del(ctx, reset.Key())
		loop := calculation.Calculation{
			Expression: fmt.Sprintf("return %s > 3", path(g, out)),
		}
		Expect(createOutput(ctx, &loop, reset.Name, g)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("read each other")),
		))
		Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(reset.Key())))
		Expect(tombstoned(ctx, reset.Key())).To(BeTrue())
	})

	Describe("One create that heals several calculations", func() {
		It(
			"Should store each, compiled or with an error status",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				a := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				b := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				ok := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", path(g, a)),
					Primary:    new(a.Key()),
				}
				MustSucceed(createOutput(ctx, &ok, UniqueChannelName(), g))
				bad := calculation.Calculation{
					Expression: fmt.Sprintf("return %s + %s", path(g, a), path(g, b)),
					Primary:    new(a.Key()),
				}
				MustSucceed(createOutput(ctx, &bad, UniqueChannelName(), g))
				del(ctx, a.Key())
				del(ctx, b.Key())
				live := createIn(ctx, g, a.Name, telem.Float32T)
				healedOk := stored(ctx, ok.Key)
				Expect(healedOk.Reads).To(Equal([]channel.Key{live.Key()}))
				Expect(healedOk.Primary).To(HaveValue(Equal(live.Key())))
				healedBad := stored(ctx, bad.Key)
				Expect(healedBad.Reads).To(ConsistOf(live.Key(), b.Key()))
				Expect(healedBad.Primary).To(HaveValue(Equal(live.Key())))
				Eventually(
					failure(ctx, ok.Key),
				).WithTimeout(2 * time.Second).
					Should(BeEmpty())
				Eventually(failure(ctx, bad.Key)).
					WithTimeout(2 * time.Second).
					Should(ContainSubstring(b.Name))
			},
		)

		It("Should store none when one of them would read itself", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			b := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			z := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			reset := createIn(ctx, g, UniqueChannelName(), telem.BooleanT)
			bad := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", path(g, b)),
				Operations: resetOn(reset.Key()),
			}
			MustSucceed(createOutput(ctx, &bad, UniqueChannelName(), g))
			cyc := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", path(g, z)),
				Operations: resetOn(reset.Key()),
			}
			cycOut := MustSucceed(createOutput(ctx, &cyc, UniqueChannelName(), g))
			del(ctx, b.Key())
			del(ctx, reset.Key())
			loop := calculation.Calculation{
				Expression: fmt.Sprintf("return %s > 3", path(g, cycOut)),
			}
			Expect(createOutput(ctx, &loop, reset.Name, g)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("read each other")),
			))
			Expect(stored(ctx, bad.Key).Operations).To(Equal(resetOn(reset.Key())))
			Expect(stored(ctx, cyc.Key).Operations).To(Equal(resetOn(reset.Key())))
			Expect(tombstoned(ctx, reset.Key())).To(BeTrue())
		})
	})
})
