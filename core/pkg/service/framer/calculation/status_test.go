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
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Status", func() {
	expectNone := func(ctx context.Context, output channel.Channel) {
		GinkgoHelper()
		Eventually(func() error {
			_, err := storedStatus(ctx, output)
			return err
		}).Should(MatchError(query.ErrNotFound))
	}
	var (
		requestFailed = HaveField("Message", "Failed to request calculation")
		compileFailed = HaveField("Message", "Failed to compile calculation")
		stepFailed    = SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Failed to run calculation"),
			HaveField("Description", ContainSubstring("integer divide by zero")),
		)
		success = calculation.Status{
			Variant: status.VariantSuccess,
			Message: "Calculation running",
		}
	)

	It("Should hold the error of a request that does not compile, once the request "+
		"returns", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		output := calculate(ctx, "return %s * 2", base)
		deleteChannel(ctx, base)
		expectStatus(ctx, output, compileFailed)
		openRequest(ctx, live, output)
		Expect(storedStatus(ctx, output)).To(SatisfyAll(
			requestFailed,
			HaveField("Variant", status.VariantError),
			HaveField("Name", output.Handle),
			HaveField("Description", ContainSubstring(base.Handle)),
			HaveField("Owner", HaveValue(Equal(statusOwner(ctx, output)))),
		))
	})

	It(
		"Should clear the error of a request that closes, and keep that of a calculation "+
			"that does not compile",
		func(ctx SpecContext) {
			base := calculate(ctx, "return %s * 2", virtual(ctx, telem.Int64T))
			dependency := calculate(ctx, "return %s * 2", base)
			output := calculate(ctx, "return %s + 1", dependency)
			first := openRequest(ctx, live, output, dependency)
			second := openRequest(ctx, live, output)
			deleteChannel(ctx, base)
			expectStatus(ctx, output, requestFailed)
			first.Close()
			Expect(storedStatus(ctx, output)).To(requestFailed)
			second.Close()
			expectNone(ctx, output)
			Expect(storedStatus(ctx, dependency)).To(
				HaveField("Variant", status.VariantError),
			)
		},
	)

	It("Should show the names of the channels of a failed step", func(ctx SpecContext) {
		base := channel.Channel{
			Handle:   UniqueChannelName(),
			Name:     "Flow rate",
			DataType: telem.Int64T,
			Virtual:  true,
		}
		commit(ctx, func(tx gorp.Tx) error {
			return svcs.Channel.NewWriter(tx).Create(ctx, &base)
		})
		output := calculate(ctx, "return 100 / %s", base)
		commit(ctx, func(tx gorp.Tx) error {
			_, err := svcs.Channel.NewWriter(tx).Apply(
				ctx,
				output.Key(),
				channel.NewSetAction(channel.SetPayload{
					Path: []string{"name"}, Value: "Fill time",
				}),
			)
			return err
		})
		openRequest(ctx, live, output)
		w := openSource(ctx, []channel.Channel{base})
		Eventually(func(g Gomega) {
			w.writeOnce(base, ints(0))
			g.Expect(storedStatus(ctx, output)).To(SatisfyAll(
				stepFailed,
				HaveField("Name", "Fill time"),
			))
		}).Should(Succeed())
	})

	It("Should name the channel of a Cesium error", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		output := calculate(ctx, "return %s * 2", base)
		svc := openGated(cesium.ChannelError{
			Key: uint32(base.Key()),
			Err: errors.New("storage failed"),
		})
		openRequest(ctx, svc.Service, output)
		expectStatus(ctx, output, SatisfyAll(requestFailed, HaveField(
			"Description",
			"failed to compile calculated channel "+output.String()+
				": channel \""+base.Handle+"\": storage failed",
		)))
	})

	It("Should hold the error of a change to a calculation that runs", func(
		ctx SpecContext,
	) {
		base := virtual(ctx, telem.Float64T)
		output := calculate(ctx, "return %s + 1", base)
		openRequest(ctx, live, output)
		// The rename makes the service compile output again, and does not check the
		// expression itself.
		deleteChannel(ctx, base)
		rename(ctx, output)
		expectStatus(ctx, output, SatisfyAll(
			compileFailed,
			HaveField("Variant", status.VariantError),
			HaveField("Description", ContainSubstring(base.Handle)),
		))
	})

	It("Should hold a failed step of a dependency after a rejected request of it",
		func(ctx SpecContext) {
			base := virtual(ctx, telem.Int64T)
			dependency := calculate(ctx, "return 100 / %s", base)
			rename(ctx, base)
			expectStatus(ctx, dependency, compileFailed)
			rejected := openRequest(ctx, live, dependency)
			Expect(storedStatus(ctx, dependency)).To(requestFailed)
			// An open rejected request starts the dependency once the rename fixes it,
			// so it would not start only as the input of its reader.
			rejected.Close()
			renameTo(ctx, base, base.Handle)
			expectNone(ctx, dependency)
			openRequest(ctx, live, calculate(ctx, "return %s * 2", dependency))
			w := openSource(ctx, []channel.Channel{base})
			Eventually(func(g Gomega) {
				w.writeOnce(base, ints(0))
				g.Expect(storedStatus(ctx, dependency)).To(stepFailed)
			}).Should(Succeed())
		},
	)

	It("Should not change after the last request closes", func(ctx SpecContext) {
		output := calculate(ctx, "return %s * 2", virtual(ctx, telem.Int64T))
		openRequest(ctx, live, output).Close()
		rename(ctx, output)
		settle(ctx)
		Expect(storedStatus(ctx, output)).Error().To(MatchError(query.ErrNotFound))
	})

	Describe("Of a running calculation", func() {
		// divider calculates 100 divided by base, and keeps each write of the status of
		// the calculation.
		type divider struct {
			base, calc channel.Channel
			request    request
			w          source
			out        stream
			mu         sync.Mutex
			writes     []calculation.Status
		}
		open := func(ctx context.Context) *divider {
			GinkgoHelper()
			d := &divider{base: virtual(ctx, telem.Int64T)}
			d.calc = calculate(ctx, "return 100 / %s", d.base)
			d.request = openRequest(ctx, live, d.calc)
			d.w = openSource(ctx, []channel.Channel{d.base})
			d.out = openStream(d.calc)
			owner := statusOwner(ctx, d.calc)
			DeferCleanup(svcs.Status.Observe().OnChange(func(
				_ context.Context,
				changes gorp.TxReader[status.Key, *status.Status[any]],
			) {
				d.mu.Lock()
				defer d.mu.Unlock()
				for change := range changes {
					if change.Kind != gorp.ChangeDelete &&
						change.Value.Owner != nil && *change.Value.Owner == owner {
						d.writes = append(d.writes, calculation.Status{
							Variant:     change.Value.Variant,
							Message:     change.Value.Message,
							Description: change.Value.Description,
						})
					}
				}
			}))
			return d
		}
		written := func(d *divider) []calculation.Status {
			d.mu.Lock()
			defer d.mu.Unlock()
			return slices.Clone(d.writes)
		}
		expectWritten := func(d *divider, want types.GomegaMatcher) {
			GinkgoHelper()
			Eventually(written).WithArguments(d).Should(want)
		}
		// writeGood flushes the frames before it, since one goroutine runs the
		// calculation of every frame in order.
		writeGood := func(d *divider) {
			GinkgoHelper()
			d.w.writeOnce(d.base, ints(5))
			d.out.expect(d.calc, ints(20))
		}
		// fail writes a frame that fails, and waits for the status of it.
		fail := func(d *divider) {
			GinkgoHelper()
			d.w.writeOnce(d.base, ints(0))
			expectWritten(d, ConsistOf(stepFailed))
		}

		It("Should hold a failed step once until its text changes", func(
			ctx SpecContext,
		) {
			d := open(ctx)
			d.w.writeOnce(d.base, ints(0))
			d.w.writeOnce(d.base, ints(0))
			fail(d)
			d.w.writeOnce(d.base, ints(0, 0))
			expectWritten(d, HaveLen(2))
			got := written(d)
			Expect(got).To(HaveEach(stepFailed))
			Expect(got[1].Description).ToNot(Equal(got[0].Description))
			writeGood(d)
			expectWritten(d, HaveLen(3))
		})

		It("Should change to a success on the first good frame after a failed step",
			func(ctx SpecContext) {
				d := open(ctx)
				writeGood(d)
				Expect(written(d)).To(BeEmpty())
				fail(d)
				writeGood(d)
				writeGood(d)
				expectWritten(d, HaveExactElements(stepFailed, success))
			},
		)

		DescribeTable("Should change to a success after a failed step and",
			func(ctx SpecContext, rebuild func(context.Context, *divider)) {
				d := open(ctx)
				fail(d)
				rebuild(ctx, d)
				writeGood(d)
				expectWritten(d, HaveExactElements(stepFailed, success))
			},
			Entry("a request of a calculation that joins the group", func(
				ctx context.Context,
				d *divider,
			) {
				openRequest(ctx, live, calculate(ctx, "return %s * 2", d.base))
			}),
			Entry("a second request", func(ctx context.Context, d *divider) {
				openRequest(ctx, live, d.calc)
			}),
			// The edit keeps the expression, so the calculation keeps its status, and a
			// new calculator runs it.
			Entry("an edit of its primary", func(ctx context.Context, d *divider) {
				Expect(creator.Apply(ctx, d.calc.Key(), calcsvc.NewSetAction(
					calcsvc.SetPayload{Path: []string{"primary"}, Value: d.base.Key()},
				))).To(Succeed())
				settle(ctx)
			}),
		)

		It("Should lose a failed step when the service opens again", func(
			ctx SpecContext,
		) {
			d := open(ctx)
			fail(d)
			d.request.Close()
			Expect(storedStatus(ctx, d.calc)).To(stepFailed)
			openRequest(ctx, openService(), d.calc)
			Expect(storedStatus(ctx, d.calc)).Error().To(MatchError(query.ErrNotFound))
			writeGood(d)
			Expect(written(d)).To(HaveExactElements(stepFailed))
		})

		It("Should keep a failed step through a rename of the channel", func(
			ctx SpecContext,
		) {
			d := open(ctx)
			fail(d)
			name := rename(ctx, d.calc)
			settle(ctx)
			// The rename gives the failure the new name of the channel.
			expectWritten(d, HaveExactElements(stepFailed, stepFailed))
			Expect(storedStatus(ctx, d.calc)).To(HaveField("Name", name))
			writeGood(d)
			expectWritten(d, HaveExactElements(stepFailed, stepFailed, success))
		})

		DescribeTable("Should keep a compile error through failed steps and rebuilds",
			// stop makes the stored calculation fail to compile.
			func(
				ctx SpecContext,
				stop func(ctx context.Context, d *divider),
				description string,
			) {
				d := open(ctx)
				stop(ctx, d)
				expectWritten(d, ContainElement(SatisfyAll(
					compileFailed,
					HaveField("Description", ContainSubstring(description)),
				)))
				d.w.writeOnce(d.base, ints(0))
				writeGood(d)
				openRequest(ctx, live, calculate(ctx, "return %s * 2", d.base))
				writeGood(d)
				Expect(written(d)).To(HaveEach(compileFailed))
			},
			// A save refuses a cycle, so renames close one: dependent takes the name
			// that calc reads.
			Entry("for a cycle", func(ctx context.Context, d *divider) {
				dependent := calculate(ctx, "return %s * 2", d.calc)
				name := d.base.Handle
				d.base.Handle = UniqueChannelName()
				commit(ctx, func(tx gorp.Tx) error {
					w := svcs.Channel.NewWriter(tx)
					if err := w.ChangeHandle(
						ctx, d.base.Key(), d.base.Handle, false,
					); err != nil {
						return err
					}
					return w.ChangeHandle(ctx, dependent.Key(), name, false)
				})
			}, "circular"),
			Entry("for a renamed input", func(ctx context.Context, d *divider) {
				d.base.Handle = rename(ctx, d.base)
			}, ""),
		)

		It("Should hold a failed step again after an input is renamed away and back",
			func(ctx SpecContext) {
				d := open(ctx)
				fail(d)
				rename(ctx, d.base)
				expectWritten(d, ContainElement(compileFailed))
				renameTo(ctx, d.base, d.base.Handle)
				expectNone(ctx, d.calc)
				settle(ctx)
				d.w.writeOnce(d.base, ints(0))
				expectStatus(ctx, d.calc, stepFailed)
			},
		)
	})
})
