// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// gatedService is a service whose compiles fail while failure holds an error.
type gatedService struct {
	*calculation.Service
	failure atomic.Pointer[error]
	// compiles counts each compile, and failures each one that failure stopped.
	compiles, failures atomic.Int32
}

func openGated(failure error) *gatedService {
	GinkgoHelper()
	g := &gatedService{}
	g.fail(failure)
	g.Service = openService(calculation.ServiceConfig{Compile: compileWith(func(
		_ channel.Key,
		compile func() (compiler.Module, error),
	) (compiler.Module, error) {
		g.compiles.Add(1)
		if err := *g.failure.Load(); err != nil {
			g.failures.Add(1)
			return compiler.Module{}, err
		}
		return compile()
	})})
	return g
}

// fail makes each compile return err, and compile again when err is nil.
func (g *gatedService) fail(err error) { g.failure.Store(&err) }

// The graph orders a batch by map iteration, so a defect in the order of a commit needs
// a reader of x before x in the batch. With 31 readers, x comes first in 1 of 32 tries.
const readerCount = 31

// defineReaders makes readers calculate x plus the index of each one.
func defineReaders(
	ctx context.Context,
	tx gorp.Tx,
	x channel.Channel,
	readers []channel.Channel,
) error {
	for i, reader := range readers {
		if err := define(
			ctx, tx, reader, fmt.Sprintf("return %%s + %d", i), x,
		); err != nil {
			return err
		}
	}
	return nil
}

var _ = Describe("Request", func() {
	errCompile := errors.New("compile failed")

	It("Should start a channel once a calculation writes it", func(ctx SpecContext) {
		base, x := virtual(ctx, telem.Int64T), virtual(ctx, telem.Int64T)
		openRequest(ctx, live, x)
		w := openSource(ctx, []channel.Channel{base})
		out := openStream(x)
		save(ctx, x, "return %s * 2", base)
		w.writeUntil(base, ints(3), out, x, ints(6))
	})

	It("Should calculate a write that comes right after it", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		w := openSource(ctx, []channel.Channel{base})
		// A group that opens too early loses only some of the writes.
		for range 10 {
			output := calculate(ctx, "return %s * 2", base)
			out := openStream(output)
			r := openRequest(ctx, live, output)
			w.writeOnce(base, ints(1, 2))
			out.expect(output, ints(2, 4))
			r.Close()
			out.stop()
		}
	})

	It("Should keep a calculation that another request holds when a request with a "+
		"repeated key closes", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		output := calculate(ctx, "return %s * 2", base)
		w := openSource(ctx, []channel.Channel{base})
		out := openStream(output)
		repeated := openRequest(ctx, live, output, output)
		openRequest(ctx, live, output)
		repeated.Close()
		w.writeOnce(base, ints(1, 2))
		out.expect(output, ints(2, 4))
	})

	It("Should keep a calculation that another request holds when a request that was "+
		"rejected closes", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		output := calculate(ctx, "return %s * 2", base)
		svc := openGated(errCompile)
		w := openSource(ctx, []channel.Channel{base})
		out := openStream(output)
		rejected := openRequest(ctx, svc.Service, output)
		svc.fail(nil)
		openRequest(ctx, svc.Service, output)
		rejected.Close()
		w.writeOnce(base, ints(1, 2))
		out.expect(output, ints(2, 4))
	})

	It("Should keep a calculation that another request holds when a request that "+
		"failed to start closes", func(ctx SpecContext) {
		bases := virtuals(ctx, telem.Int64T, 2)
		healthy := calculate(ctx, "return %s * 2", bases[0])
		broken := calculate(ctx, "return %s * 2", bases[1])
		svc := openService(calculation.ServiceConfig{Compile: compileWith(func(
			output channel.Key,
			compile func() (compiler.Module, error),
		) (compiler.Module, error) {
			mod, err := compile()
			if output == broken.Key() {
				mod.WASM = []byte{1, 2, 3}
			}
			return mod, err
		})})
		w := openSource(ctx, bases[:1])
		out := openStream(healthy)
		openRequest(ctx, svc, healthy)
		moved := openRequest(ctx, svc, healthy)
		Expect(moved.Set(ctx, channel.Keys{broken.Key()})).
			To(MatchError(ContainSubstring("failed to open calculator")))
		moved.Close()
		w.writeOnce(bases[0], ints(1, 2))
		out.expect(healthy, ints(2, 4))
	})

	It("Should keep a calculation that another request holds when a request that "+
		"names a deleted channel closes", func(ctx SpecContext) {
		base, gone := virtual(ctx, telem.Int64T), virtual(ctx, telem.Int64T)
		output := calculate(ctx, "return %s * 2", base)
		deleteChannel(ctx, gone)
		w := openSource(ctx, []channel.Channel{base})
		out := openStream(output)
		openRequest(ctx, live, output)
		failed := openRequest(ctx, live)
		Expect(failed.Set(ctx, channel.Keys{output.Key(), gone.Key()})).
			To(MatchError(query.ErrNotFound))
		failed.Close()
		w.writeOnce(base, ints(1, 2))
		out.expect(output, ints(2, 4))
	})

	It("Should start again when the calculation that another one reads is created "+
		"again", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		output := calculate(ctx, "return %s * 2", base)
		dependent := calculate(ctx, "return %s + 1", output)
		// The dependent compiles only while a calculation writes output, so the graph
		// keeps output as its dependency while output has none.
		var (
			deleted             atomic.Bool
			rejected, recreated = make(chan struct{}, 1), make(chan struct{}, 1)
		)
		notify := func(c chan struct{}) {
			select {
			case c <- struct{}{}:
			default:
			}
		}
		svc := openService(calculation.ServiceConfig{Compile: func(
			ctx context.Context,
			db *gorp.DB,
			cfgs ...compiler.Config,
		) (compiler.Module, error) {
			calcs, err := svcs.Calculation.Outputs(ctx, db, output.Key())
			if err != nil {
				return compiler.Module{}, err
			}
			_, writes := calcs[output.Key()]
			switch key := cfgs[0].Channel.Key(); {
			case key == dependent.Key() && !writes:
				notify(rejected)
				return compiler.Module{}, errCompile
			case key == output.Key() && deleted.Load():
				notify(recreated)
			}
			return compiler.Compile(ctx, db, cfgs...)
		}})
		w := openSource(ctx, []channel.Channel{base})
		out := openStream(output)
		reader := openRequest(ctx, svc, dependent)
		openRequest(ctx, svc, output)
		commit(ctx, func(tx gorp.Tx) error { return undefine(ctx, tx, output) })
		Eventually(rejected).Should(Receive())
		deleted.Store(true)
		save(ctx, output, "return %s * 3", base)
		Eventually(recreated).Should(Receive())
		reader.Close()
		w.writeUntil(base, ints(1, 2), out, output, ints(3, 6))
	})

	Describe("On a calculation that one commit changes with its readers", func() {
		DescribeTable("Should start x when one commit creates x and its readers, and",
			func(ctx SpecContext, renames bool) {
				base, x := virtual(ctx, telem.Int64T), virtual(ctx, telem.Int64T)
				readers := virtuals(ctx, telem.Int64T, readerCount)
				reading := openRequest(ctx, live, readers...)
				openRequest(ctx, live, x)
				w := openSource(ctx, []channel.Channel{base})
				out := openStream(x)
				commit(ctx, func(tx gorp.Tx) error {
					if renames {
						x.Name = UniqueChannelName()
						if err := svcs.Channel.NewWriter(tx).
							Rename(ctx, x.Key(), x.Name, false); err != nil {
							return err
						}
					}
					if err := define(ctx, tx, x, "return %s * 2", base); err != nil {
						return err
					}
					return defineReaders(ctx, tx, x, readers)
				})
				w.writeUntil(base, ints(3), out, x, ints(6))
				// Now only the request on x keeps it calculated.
				reading.Close()
				w.writeUntil(base, ints(5), out, x, ints(10))
			},
			Entry("keeps its name", false),
			Entry("renames it", true),
		)

		It("Should keep a reader after the request on x closes", func(ctx SpecContext) {
			base, x := virtual(ctx, telem.Int64T), virtual(ctx, telem.Int64T)
			readers := virtuals(ctx, telem.Int64T, readerCount)
			openRequest(ctx, live, readers...)
			rm := openRequest(ctx, live, x)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(readers[0])
			commit(ctx, func(tx gorp.Tx) error {
				if err := define(ctx, tx, x, "return %s * 2", base); err != nil {
					return err
				}
				return defineReaders(ctx, tx, x, readers)
			})
			w.writeUntil(base, ints(3), out, readers[0], ints(6))
			rm.Close()
			w.writeUntil(base, ints(5), out, readers[0], ints(10))
		})

		It("Should run the new definitions when one commit deletes and creates x and "+
			"its reader", func(ctx SpecContext) {
			chs := virtuals(ctx, telem.Int64T, 3)
			base, x, y := chs[0], chs[1], chs[2]
			commit(ctx, func(tx gorp.Tx) error {
				if err := define(ctx, tx, x, "return %s * 2", base); err != nil {
					return err
				}
				return define(ctx, tx, y, "return %s + 1", x)
			})
			reading := openRequest(ctx, live, y)
			openRequest(ctx, live, x)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(x)
			w.writeUntil(base, ints(3), out, x, ints(6))
			commit(ctx, func(tx gorp.Tx) error {
				for _, output := range []channel.Channel{x, y} {
					if err := undefine(ctx, tx, output); err != nil {
						return err
					}
				}
				if err := define(ctx, tx, x, "return %s * 3", base); err != nil {
					return err
				}
				return define(ctx, tx, y, "return %s + 7", x)
			})
			w.writeUntil(base, ints(3), out, x, ints(9))
			reading.Close()
			w.writeUntil(base, ints(5), out, x, ints(15))
		})

		// The service can hold the old reads of a calculation, and with them a cycle
		// that no stored calculation has. It handles the changes of a commit in random
		// order.
		It("Should calculate after one commit turns the reads round", func(
			ctx SpecContext,
		) {
			for range 12 {
				chs := virtuals(ctx, telem.Int64T, 4)
				r, base, a, top := chs[0], chs[1], chs[2], chs[3]
				save(ctx, a, "return %s * 2", r)
				save(ctx, top, "return %s + 1", r)
				openRequest(ctx, live, a)
				openRequest(ctx, live, top)
				settle(ctx)
				commit(ctx, func(tx gorp.Tx) error {
					if err := define(ctx, tx, a, "return %s * 2", base); err != nil {
						return err
					}
					if err := define(ctx, tx, r, "return %s * 2", a); err != nil {
						return err
					}
					return define(ctx, tx, top, "return %s + 2", r)
				})
				settle(ctx)
				out := openStream(top)
				openSource(ctx, []channel.Channel{base}).
					writeUntil(base, ints(1), out, top, ints(6))
			}
		})
	})

	// The service can hold the old reads of a calculation, and with them a cycle that
	// no stored calculation has. It handles each commit before the next.
	DescribeTable("Should calculate a channel that reads its old reader after another "+
		"calculation stops to compile",
		func(ctx SpecContext, stop func(context.Context, channel.Channel)) {
			chs := virtuals(ctx, telem.Int64T, 6)
			r, other, base := chs[0], chs[1], chs[2]
			a, beside, top := chs[3], chs[4], chs[5]
			save(ctx, beside, "return %s + %s", r, other)
			save(ctx, a, "return %s * 2", r)
			openRequest(ctx, live, beside)
			openRequest(ctx, live, a)
			settle(ctx)
			stop(ctx, other)
			settle(ctx)
			save(ctx, a, "return %s * 2", base)
			settle(ctx)
			save(ctx, r, "return %s * 2", a)
			settle(ctx)
			save(ctx, top, "return %s + 1", r)
			openRequest(ctx, live, top)
			out := openStream(top)
			openSource(ctx, []channel.Channel{base}).
				writeUntil(base, ints(1), out, top, ints(5))
		},
		Entry("since its input was deleted", deleteChannel),
		Entry("since its input became text", func(
			ctx context.Context,
			input channel.Channel,
		) {
			save(ctx, input, `return "text"`)
		}),
	)

	Describe("On a stored calculation that does not compile", func() {
		// broken creates base and x, whose stored calculation reads the old name of
		// base, so that each compile of x fails.
		broken := func(ctx context.Context) (base, x channel.Channel) {
			GinkgoHelper()
			base, x = virtual(ctx, telem.Int64T), virtual(ctx, telem.Int64T)
			save(ctx, x, "return %s * 2", base)
			base.Name = rename(ctx, base)
			return base, x
		}

		DescribeTable("Should start once x is fixed, and stop when it closes", func(
			ctx SpecContext,
			fix func(ctx context.Context, base, x channel.Channel),
		) {
			base, x := broken(ctx)
			rm := openRequest(ctx, live, x)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(x)
			fix(ctx, base, x)
			w.writeUntil(base, ints(3), out, x, ints(9))
			rm.Close()
			w.writeUntilSilent(base, out, x)
		},
			Entry("in one commit that deletes and creates its calculation", func(
				ctx context.Context,
				base, x channel.Channel,
			) {
				commit(ctx, func(tx gorp.Tx) error {
					if err := undefine(ctx, tx, x); err != nil {
						return err
					}
					return define(ctx, tx, x, "return %s * 3", base)
				})
			}),
			Entry("in a commit after the one that deletes its calculation", func(
				ctx context.Context,
				base, x channel.Channel,
			) {
				commit(ctx, func(tx gorp.Tx) error { return undefine(ctx, tx, x) })
				save(ctx, x, "return %s * 3", base)
			}),
			Entry("after a rename of x", func(
				ctx context.Context,
				base, x channel.Channel,
			) {
				rename(ctx, x)
				save(ctx, x, "return %s * 3", base)
			}),
		)

		It("Should start a reader of x once x is fixed", func(ctx SpecContext) {
			base, x := broken(ctx)
			y := virtual(ctx, telem.Int64T)
			save(ctx, y, "return %s + 1", x)
			rm := openRequest(ctx, live, y)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(y)
			save(ctx, x, "return %s * 3", base)
			w.writeUntil(base, ints(3), out, y, ints(10))
			rm.Close()
			w.writeUntilSilent(base, out, y)
		})

		It("Should stop x once the last of two requests closes, when the first closed "+
			"before the fix", func(ctx SpecContext) {
			base, x := broken(ctx)
			first, second := openRequest(ctx, live, x), openRequest(ctx, live, x)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(x)
			first.Close()
			save(ctx, x, "return %s * 3", base)
			w.writeUntil(base, ints(3), out, x, ints(9))
			second.Close()
			w.writeUntilSilent(base, out, x)
		})

		It("Should count a request that a rename of x rejects again only once", func(
			ctx SpecContext,
		) {
			base, x := broken(ctx)
			z := virtual(ctx, telem.Int64T)
			svc := openGated(nil)
			rm := openRequest(ctx, svc.Service, x)
			openRequest(ctx, svc.Service, z)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(x, z)
			before := svc.compiles.Load()
			rename(ctx, x)
			// The close comes after the rename compiles the request again.
			Eventually(svc.compiles.Load).Should(BeNumerically(">", before))
			rm.Close()
			// z starts in the commit that fixes x, so once z streams, x would too.
			commit(ctx, func(tx gorp.Tx) error {
				if err := define(ctx, tx, x, "return %s * 3", base); err != nil {
					return err
				}
				return define(ctx, tx, z, "return %s * 5", base)
			})
			w.writeUntil(base, ints(3), out, z, ints(15))
			w.writeUntilSilent(base, out, x)
		})

		It("Should close after x is deleted", func(ctx SpecContext) {
			_, x := broken(ctx)
			rm := openRequest(ctx, live, x)
			deleteChannel(ctx, x)
			rm.Close()
		})
	})

	Describe("Rejected", func() {
		// rejecting is a service that rejects each request until svc.fail(nil), with a
		// calculation of twice base, a writer to base, and a stream of the calculation.
		type rejecting struct {
			svc        *gatedService
			base, calc channel.Channel
			w          source
			out        stream
		}
		open := func(ctx context.Context) rejecting {
			GinkgoHelper()
			r := rejecting{base: virtual(ctx, telem.Int64T)}
			r.calc = calculate(ctx, "return %s * 2", r.base)
			// A create that reaches svc after a request compiles calc once more.
			settle(ctx)
			r.svc = openGated(errCompile)
			r.w = openSource(ctx, []channel.Channel{r.base})
			r.out = openStream(r.calc)
			return r
		}
		// expect waits until a write of in to the base gives want.
		expect := func(r rejecting, in, want int64) {
			GinkgoHelper()
			r.w.writeUntil(r.base, ints(in), r.out, r.calc, ints(want))
		}
		const compileFailed = "Failed to compile calculation"

		It("Should start each request when a change fixes the calculation, and stop "+
			"once each closes", func(ctx SpecContext) {
			r := open(ctx)
			first := openRequest(ctx, r.svc.Service, r.calc)
			second := openRequest(ctx, r.svc.Service, r.calc)
			r.svc.fail(nil)
			save(ctx, r.calc, "return %s * 3", r.base)
			expect(r, 1, 3)
			first.Close()
			expect(r, 2, 6)
			second.Close()
			r.w.writeUntilSilent(r.base, r.out, r.calc)
		})

		It("Should start when a retry compiles the calculation", func(ctx SpecContext) {
			r := open(ctx)
			openRequest(ctx, r.svc.Service, r.calc)
			r.svc.fail(resolver.ErrLookupsChanged)
			// retried schedules a retry, and its close leaves only the rejected request
			// for the retry to start.
			retried := openRequest(ctx, r.svc.Service, r.calc)
			retried.Close()
			r.svc.fail(nil)
			expect(r, 1, 2)
		})

		It("Should keep one request and report the new error when a change fails again",
			func(ctx SpecContext) {
				r := open(ctx)
				rm := openRequest(ctx, r.svc.Service, r.calc)
				r.svc.fail(errors.New("compile failed again"))
				save(ctx, r.calc, "return %s * 3", r.base)
				Eventually(storedStatus).WithArguments(ctx, r.calc).Should(SatisfyAll(
					HaveField("Message", "Failed to request calculation"),
					HaveField("Description", ContainSubstring("compile failed again")),
				))
				r.svc.fail(nil)
				save(ctx, r.calc, "return %s * 4", r.base)
				expect(r, 1, 4)
				rm.Close()
				r.w.writeUntilSilent(r.base, r.out, r.calc)
			},
		)

		It("Should start a reader of a reader of the fixed calculation", func(
			ctx SpecContext,
		) {
			r := open(ctx)
			top := calculate(
				ctx,
				"return %s * 2",
				calculate(ctx, "return %s * 2", r.calc),
			)
			out := openStream(top)
			openRequest(ctx, r.svc.Service, top)
			r.svc.fail(nil)
			save(ctx, r.calc, "return %s * 3", r.base)
			r.w.writeUntil(r.base, ints(1), out, top, ints(12))
		})

		It("Should compile a calculation that fails again once for all of its requests",
			func(ctx SpecContext) {
				r := open(ctx)
				for range 3 {
					openRequest(ctx, r.svc.Service, r.calc)
				}
				Expect(r.svc.failures.Load()).To(BeEquivalentTo(3))
				save(ctx, r.calc, "return %s * 3", r.base)
				settle(ctx)
				Expect(r.svc.failures.Load()).To(BeEquivalentTo(4))
			},
		)

		It("Should keep a request of a calculation that a reader started, when that "+
			"calculation is deleted and created again", func(ctx SpecContext) {
			r := open(ctx)
			reader := calculate(ctx, "return %s + 1", r.calc)
			openRequest(ctx, r.svc.Service, r.calc)
			r.svc.fail(nil)
			reading := openRequest(ctx, r.svc.Service, reader)
			expect(r, 1, 2)
			commit(ctx, func(tx gorp.Tx) error { return undefine(ctx, tx, r.calc) })
			settle(ctx)
			reading.Close()
			save(ctx, r.calc, "return %s * 3", r.base)
			expect(r, 1, 3)
		})

		It("Should compile an edit once, and not again at the next request", func(
			ctx SpecContext,
		) {
			r := open(ctx)
			r.svc.fail(nil)
			openRequest(ctx, r.svc.Service, r.calc)
			save(ctx, r.calc, "return %s * 3", r.base)
			settle(ctx)
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(2))
			openRequest(ctx, r.svc.Service, r.calc)
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(2))
		})

		It("Should not compile again for a change that the calculation does not read",
			func(ctx SpecContext) {
				r := open(ctx)
				openRequest(ctx, r.svc.Service, r.calc)
				Expect(r.svc.failures.Load()).To(BeEquivalentTo(1))
				calculate(ctx, "return %s * 2", virtual(ctx, telem.Int64T))
				settle(ctx)
				Expect(r.svc.failures.Load()).To(BeEquivalentTo(1))
			},
		)

		It("Should not compile again when a plot of a channel that the calculation "+
			"reads opens or closes", func(ctx SpecContext) {
			r := open(ctx)
			readers := []channel.Channel{
				calculate(ctx, "return %s * 2", r.calc),
				calculate(ctx, "return %s * 2", r.base),
			}
			settle(ctx)
			for _, reader := range readers {
				openRequest(ctx, r.svc.Service, reader)
			}
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(2))
			r.svc.fail(nil)
			By("Starting a calculation")
			openRequest(ctx, r.svc.Service, r.calc)
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(3))
			By("Requesting a calculation that runs")
			second := openRequest(ctx, r.svc.Service, r.calc)
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(3))
			By("Requesting a channel that no calculation writes")
			plain := openRequest(ctx, r.svc.Service, r.base)
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(3))
			By("Releasing a calculation that still runs")
			Expect(second.Set(ctx, nil)).To(Succeed())
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(3))
			By("Releasing a channel that no calculation writes")
			Expect(plain.Set(ctx, nil)).To(Succeed())
			Expect(r.svc.compiles.Load()).To(BeEquivalentTo(3))
		})

		DescribeTable("Should take an edit that a reader refused once the reader",
			func(ctx SpecContext, release func(
				ctx context.Context,
				r rejecting,
				reader channel.Channel,
				reading request,
			),
			) {
				r := open(ctx)
				r.svc.fail(nil)
				reader := calculate(ctx, "return i64(1) + %s", r.calc)
				openRequest(ctx, r.svc.Service, r.calc)
				reading := openRequest(ctx, r.svc.Service, reader)
				expect(r, 1, 2)
				// The reader cannot add an int64 and the float64 that calc now writes.
				save(ctx, r.calc, "return f64(%s) * 3.0", r.base)
				expectStatus(ctx, r.calc, HaveField("Message", compileFailed))
				release(ctx, r, reader, reading)
				r.w.writeUntil(
					r.base, ints(1), r.out, r.calc, telem.NewSeriesV(3.0),
				)
			},
			Entry("stops", func(
				ctx context.Context,
				_ rejecting,
				_ channel.Channel,
				reading request,
			) {
				Expect(reading.Set(ctx, nil)).To(Succeed())
			}),
			Entry("no longer reads it", func(
				ctx context.Context,
				r rejecting,
				reader channel.Channel,
				_ request,
			) {
				save(ctx, reader, "return %s", r.base)
			}),
		)

		It("Should take an edit that a reader refused once the reader compiles again",
			func(ctx SpecContext) {
				chs := virtuals(ctx, telem.Int64T, 3)
				base, low, high := chs[0], chs[1], chs[2]
				save(ctx, low, "return %s * 2", base)
				save(ctx, high, "return %s", low)
				openRequest(ctx, live, high)
				w := openSource(ctx, []channel.Channel{base})
				out := openStream(high)
				w.writeUntil(base, ints(1), out, high, ints(2))
				// high writes int64 and cannot return the float64 that low now writes.
				save(ctx, low, "return f64(%s) * 3.0", base)
				settle(ctx)
				save(ctx, high, "return i64(%s) + 1", low)
				settle(ctx)
				w.writeUntil(base, ints(1), out, high, ints(4))
			},
		)

		DescribeTable("Should take an edit refused for a cycle once the calculation "+
			"between",
			func(ctx SpecContext, release func(
				ctx context.Context,
				middle, top channel.Channel,
				reading request,
			),
			) {
				r := open(ctx)
				r.svc.fail(nil)
				middle := calculate(ctx, "return %s", r.calc)
				top := calculate(ctx, "return i64(1) + %s", middle)
				openRequest(ctx, r.svc.Service, r.calc)
				reading := openRequest(ctx, r.svc.Service, top)
				expect(r, 1, 2)
				// The graph keeps the middle that reads calc, since top cannot compile
				// with the new one. So the edit of calc closes a cycle in the graph,
				// and none in the store.
				save(ctx, middle, "return f64(%s)", r.base)
				expectStatus(ctx, middle, HaveField("Message", compileFailed))
				save(ctx, r.calc, "return i64(%s) + 4", middle)
				expectStatus(ctx, r.calc, HaveField("Message", compileFailed))
				release(ctx, middle, top, reading)
				expect(r, 1, 5)
			},
			Entry("stops", func(
				ctx context.Context,
				_, _ channel.Channel,
				reading request,
			) {
				Expect(reading.Set(ctx, nil)).To(Succeed())
			}),
			// The edit of top lets the graph take the one of middle, and only that lets
			// it take the one of calc.
			Entry("changes", func(
				ctx context.Context,
				middle, top channel.Channel,
				_ request,
			) {
				save(ctx, top, "return f64(1) + %s", middle)
			}),
		)
	})

	Describe("On a group that runs", func() {
		It("Should keep the group when a request that joins it is cancelled", func(
			ctx SpecContext,
		) {
			base := virtual(ctx, telem.Int64T)
			held := calculate(ctx, "return %s * 2", base)
			joined := calculate(ctx, "return %s * 3", base)
			reqCtx, cancelReq := context.WithCancel(ctx)
			defer cancelReq()
			svc := openService(calculation.ServiceConfig{Compile: compileWith(func(
				output channel.Key,
				compile func() (compiler.Module, error),
			) (compiler.Module, error) {
				if output == joined.Key() {
					defer cancelReq()
				}
				return compile()
			})})
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(held)
			openRequest(ctx, svc, held)
			openRequest(reqCtx, svc, joined)
			w.writeOnce(base, ints(1, 2))
			out.expect(held, ints(2, 4))
		})

		It("Should keep the state of each calculation when groups merge", func(
			ctx SpecContext,
		) {
			bases := virtuals(ctx, telem.Int64T, 3)
			outputs := make([]channel.Channel, len(bases))
			for i, base := range bases {
				outputs[i] = calculateWith(ctx, calctestutil.Calculation{
					Expression: expr("return %s", base),
					Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{
						Window: calcsvc.Window{Duration: new(telem.Hour)},
					}}},
				})
			}
			openRequest(ctx, live, outputs...)
			w := openSource(ctx, bases)
			out := openStream(outputs...)
			expectMax := func(samples telem.Series) {
				GinkgoHelper()
				for i, base := range bases {
					w.writeOnce(base, samples)
					out.expect(outputs[i], ints(9))
				}
				Consistently(out.out, 50*time.Millisecond).ShouldNot(Receive())
			}
			expectMax(ints(9))
			sum := calculate(ctx, "return %s + %s + %s", outputs...)
			sums := openStream(sum)
			openRequest(ctx, live, sum)
			expectMax(ints(1, 2))
			// A calculation that did not move keeps its value, but sum reads a new one.
			sums.expect(sum, ints(27))
			// The groups update again, after the merge.
			openRequest(ctx, live, calculate(
				ctx, "return %s", virtual(ctx, telem.Int64T),
			))
			expectMax(ints(1, 2))
		})

		It("Should start only the group of a new request", func(ctx SpecContext) {
			core, logs := observer.New(zapcore.InfoLevel)
			svc := openService(calculation.ServiceConfig{Instrumentation: alamos.New(
				"test",
				alamos.WithLogger(MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				}))),
			)})
			for range 2 {
				openRequest(ctx, svc, calculate(
					ctx, "return %s", virtual(ctx, telem.Int64T),
				))
			}
			Expect(logs.FilterMessage("group started").Len()).To(Equal(2))
		})

		It("Should run an edit after the delete of another calculation of the group, "+
			"and a reader of that one once an edit fixes it", func(ctx SpecContext) {
			base := virtual(ctx, telem.Int64T)
			edited := calculate(ctx, "return %s * 2", base)
			deleted := calculate(ctx, "return %s * 2", base)
			reader := calculate(ctx, "return %s * 5", deleted)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(edited, reader)
			openRequest(ctx, live, edited, deleted, reader)
			w.writeUntil(base, ints(1), out, reader, ints(10))
			// A change of deleted that comes after its delete would drop it too.
			settle(ctx)
			deleteChannel(ctx, deleted)
			save(ctx, edited, "return %s * 3", base)
			w.writeUntil(base, ints(1), out, edited, ints(3))
			Expect(storedStatus(ctx, edited)).Error().To(MatchError(query.ErrNotFound))
			save(ctx, reader, "return %s * 7", base)
			w.writeUntil(base, ints(1), out, reader, ints(7))
		})

		// The change names a reader of edited, but no reader of that one.
		DescribeTable("Should run a reader of a reader of edited after the delete of "+
			"the channel that edited reads",
			func(ctx SpecContext, fix func(
				ctx context.Context,
				base, deleted, edited channel.Channel,
			),
			) {
				base := virtual(ctx, telem.Int64T)
				deleted := calculate(ctx, "return %s * 2", base)
				edited := calculate(ctx, "return %s * 5", deleted)
				middle := calculate(ctx, "return %s", edited)
				reader := calculate(ctx, "return %s + 1", middle)
				w := openSource(ctx, []channel.Channel{base})
				out := openStream(reader)
				openRequest(ctx, live, reader)
				w.writeUntil(base, ints(1), out, reader, ints(11))
				settle(ctx)
				fix(ctx, base, deleted, edited)
				w.writeUntil(base, ints(1), out, reader, ints(8))
			},
			Entry("when the same commit edits it", func(
				ctx context.Context,
				base, deleted, edited channel.Channel,
			) {
				commit(ctx, func(tx gorp.Tx) error {
					if err := define(
						ctx, tx, edited, "return %s * 7", base,
					); err != nil {
						return err
					}
					return svcs.Channel.NewWriter(tx).Delete(ctx, deleted.Key(), false)
				})
			}),
			Entry("when a later commit edits it", func(
				ctx context.Context,
				base, deleted, edited channel.Channel,
			) {
				deleteChannel(ctx, deleted)
				settle(ctx)
				save(ctx, edited, "return %s * 7", base)
			}),
		)

		It("Should report an edit that the group cannot start with, and start the "+
			"requests of other groups", func(ctx SpecContext) {
			base, other := virtual(ctx, telem.Int64T), virtual(ctx, telem.Int64T)
			// A request for both starts unrelated first, since it has the lower key.
			unrelated := calculate(ctx, "return %s * 5", other)
			edited := calculate(ctx, "return %s * 2", base)
			var broken atomic.Bool
			svc := openService(calculation.ServiceConfig{Compile: compileWith(func(
				output channel.Key,
				compile func() (compiler.Module, error),
			) (compiler.Module, error) {
				mod, err := compile()
				if output == edited.Key() && broken.Load() {
					mod.WASM = []byte{1, 2, 3}
				}
				return mod, err
			})})
			w := openSource(ctx, []channel.Channel{base, other})
			out := openStream(edited, unrelated)
			openRequest(ctx, svc, edited)
			w.writeUntil(base, ints(1), out, edited, ints(2))
			broken.Store(true)
			save(ctx, edited, "return %s * 3", base)
			expectStatus(
				ctx,
				edited,
				HaveField("Message", "Failed to start calculation"),
			)
			openRequest(ctx, svc, other, unrelated)
			w.writeUntil(other, ints(1), out, unrelated, ints(5))
			w.writeUntil(base, ints(1), out, edited, ints(2))

			By("Requesting a calculation of each group")
			rm := openRequest(ctx, svc)
			Expect(rm.Set(ctx, channel.Keys{unrelated.Key(), edited.Key()})).
				To(MatchError(ContainSubstring("failed to open calculator")))

			By("Editing the calculation of the other group")
			save(ctx, unrelated, "return %s * 6", other)
			w.writeUntil(other, ints(1), out, unrelated, ints(6))
			settle(ctx)
			Expect(
				storedStatus(ctx, unrelated),
			).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should keep the group when a calculator that joins it fails to open", func(
			ctx SpecContext,
		) {
			base := virtual(ctx, telem.Int64T)
			held := calculate(ctx, "return %s * 2", base)
			joined := calculate(ctx, "return %s * 3", base)
			var compiled atomic.Int32
			svc := openService(calculation.ServiceConfig{Compile: compileWith(func(
				output channel.Key,
				compile func() (compiler.Module, error),
			) (compiler.Module, error) {
				mod, err := compile()
				if output == joined.Key() && compiled.Add(1) == 1 {
					mod.WASM = []byte{1, 2, 3}
				}
				return mod, err
			})})
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(held, joined)
			openRequest(ctx, svc, held)
			rm := openRequest(ctx, svc)
			Expect(rm.Set(ctx, channel.Keys{joined.Key()})).
				To(MatchError(ContainSubstring("failed to open calculator")))
			w.writeOnce(base, ints(1, 2))
			out.expect(held, ints(2, 4))

			By("Opening the calculator again after a change to its channel")
			rename(ctx, joined)
			w.writeUntil(base, ints(1, 2), out, joined, ints(3, 6))
			w.writeOnce(base, ints(1, 2))
			Expect(out.expect(joined, ints(3, 6)).Get(held.Key()).Series).
				To(ConsistOf(MatchSeriesData(ints(2, 4))))
		})
	})
})
