// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"context"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

var _ = Describe("Pipeline", func() {
	errRead := errors.New("read failed")

	// open flows a StreamIterator whose routine runs f. Closing the output stream on
	// exit matches the contract of a real StreamIterator.
	open := func(
		f func(
			context.Context,
			confluence.Outlet[iterator.Request],
			confluence.Inlet[iterator.Response],
		) error,
	) *iterator.Pipeline {
		GinkgoHelper()
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		req := confluence.NewStream[iterator.Request]()
		res := confluence.NewStream[iterator.Response]()
		res.Acquire(1)
		sCtx.Go(func(ctx context.Context) error {
			defer res.Close()
			defer GinkgoRecover()
			return f(ctx, req, res)
		})
		return &iterator.Pipeline{
			Requests:  req,
			Responses: res,
			Shutdown:  cancel,
			WaitGroup: sCtx,
		}
	}

	// expectReturns fails the spec with every goroutine's stack if f stalls.
	expectReturns := func(f func()) {
		GinkgoHelper()
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			f()
		}()
		Eventually(done).WithTimeout(10*time.Second).Should(BeClosed(), func() string {
			stacks := make([]byte, 1<<20)
			return string(stacks[:runtime.Stack(stacks, true)])
		})
	}

	It("Should return the ack of a request and collect its data", func() {
		p := open(func(
			_ context.Context,
			in confluence.Outlet[iterator.Request],
			out confluence.Inlet[iterator.Response],
		) error {
			Eventually(in.Outlet()).Should(Receive())
			Eventually(out.Inlet()).Should(BeSent(iterator.Response{
				Variant: iterator.ResponseVariantData,
				SeqNum:  3,
			}))
			Eventually(out.Inlet()).Should(BeSent(iterator.Response{
				Variant: iterator.ResponseVariantAck,
				Ack:     true,
				SeqNum:  3,
			}))
			Eventually(in.Outlet()).Should(BeClosed())
			return nil
		})
		var value []iterator.Response
		expectReturns(func() {
			Expect(p.Exec(iterator.Request{}, &value).Ack).To(BeTrue())
			Expect(value).To(HaveLen(1))
			Expect(value[0].SeqNum).To(Equal(3))
			Expect(p.Close()).To(Succeed())
		})
	})

	Describe("ExecFunc", func() {
		// openTwoData flows a StreamIterator that answers one request with two data
		// responses, numbered 1 and 2, and an ack.
		openTwoData := func() *iterator.Pipeline {
			GinkgoHelper()
			return open(func(
				_ context.Context,
				in confluence.Outlet[iterator.Request],
				out confluence.Inlet[iterator.Response],
			) error {
				Eventually(in.Outlet()).Should(Receive())
				for seq := 1; seq <= 2; seq++ {
					Eventually(out.Inlet()).Should(BeSent(iterator.Response{
						Variant: iterator.ResponseVariantData,
						SeqNum:  seq,
					}))
				}
				Eventually(out.Inlet()).Should(BeSent(iterator.Response{
					Variant: iterator.ResponseVariantAck,
					Ack:     true,
				}))
				Eventually(in.Outlet()).Should(BeClosed())
				return nil
			})
		}

		It("Should give each data response to emit in order, then return the ack",
			func() {
				p := openTwoData()
				var seqs []int
				expectReturns(func() {
					Expect(p.ExecFunc(
						iterator.Request{},
						func(res iterator.Response) error {
							seqs = append(seqs, res.SeqNum)
							return nil
						},
					).Ack).To(BeTrue())
					Expect(seqs).To(Equal([]int{1, 2}))
					Expect(p.Close()).To(Succeed())
				})
			})

		// openEndless flows a StreamIterator that answers a request with data until its
		// context ends, and then returns stopped, or the context error when it is nil.
		openEndless := func(stopped error) *iterator.Pipeline {
			GinkgoHelper()
			return open(func(
				ctx context.Context,
				in confluence.Outlet[iterator.Request],
				out confluence.Inlet[iterator.Response],
			) error {
				Eventually(in.Outlet()).Should(Receive())
				for {
					if err := signal.SendUnderContext(
						ctx,
						out.Inlet(),
						iterator.Response{Variant: iterator.ResponseVariantData},
					); err != nil {
						return errors.Combine(stopped, err)
					}
				}
			})
		}

		It("Should stop a stream that still sends when emit fails", func() {
			p := openEndless(nil)
			errEmit := errors.New("emit failed")
			fail := func(iterator.Response) error { return errEmit }
			onlyEmit := SatisfyAll(
				MatchError(errEmit),
				Not(MatchError(ContainSubstring("canceled"))),
			)
			expectReturns(func() {
				for range 2 {
					ack := p.ExecFunc(iterator.Request{}, fail)
					Expect(ack.Ack).To(BeFalse())
					Expect(ack.Error).To(onlyEmit)
				}
				Expect(p.Close()).To(onlyEmit)
			})
		})

		DescribeTable("A panic of emit", func(stopped error, closes OmegaMatcher) {
			p := openEndless(stopped)
			expectReturns(func() {
				Expect(func() {
					p.ExecFunc(
						iterator.Request{},
						func(iterator.Response) error { panic("emit broke") },
					)
				}).To(PanicWith("emit broke"))
				Expect(p.Close()).To(closes)
			})
		},
			Entry("Should stop a stream that still sends", nil, Succeed()),
			Entry("Should keep an error of the stream", errRead, MatchError(errRead)),
		)
	})

	It("Should return the error of an exit before the request is read", func() {
		exited := make(chan struct{})
		p := open(func(
			context.Context,
			confluence.Outlet[iterator.Request],
			confluence.Inlet[iterator.Response],
		) error {
			defer close(exited)
			return errRead
		})
		Eventually(exited).Should(BeClosed())
		var value []iterator.Response
		expectReturns(func() {
			Expect(p.Exec(iterator.Request{}, &value).Error).To(MatchError(errRead))
			Expect(p.Exec(iterator.Request{}, &value).Error).To(MatchError(errRead))
			Expect(p.Close()).To(MatchError(errRead))
			Expect(p.Close()).To(Succeed())
			Expect(p.Exec(iterator.Request{}, &value).Error).
				To(MatchError(iterator.ErrClosed))
		})
	})

	It("Should return the error of an exit after the request is read", func() {
		p := open(func(
			_ context.Context,
			in confluence.Outlet[iterator.Request],
			_ confluence.Inlet[iterator.Response],
		) error {
			Eventually(in.Outlet()).Should(Receive())
			return errRead
		})
		var value []iterator.Response
		expectReturns(func() {
			Expect(p.Exec(iterator.Request{}, &value).Error).To(MatchError(errRead))
			Expect(p.Close()).To(MatchError(errRead))
		})
	})

	It("Should return an error for an exit that reports no error", func() {
		p := open(func(
			context.Context,
			confluence.Outlet[iterator.Request],
			confluence.Inlet[iterator.Response],
		) error {
			return nil
		})
		var value []iterator.Response
		expectReturns(func() {
			Expect(p.Exec(iterator.Request{}, &value).Error).To(SatisfyAll(
				MatchError(iterator.ErrClosed),
				MatchError(ContainSubstring("without a response")),
			))
			Expect(p.Close()).To(MatchError(iterator.ErrClosed))
		})
	})

	It("Should return when a routine outlives the output stream", func() {
		p := open(func(
			_ context.Context,
			in confluence.Outlet[iterator.Request],
			out confluence.Inlet[iterator.Response],
		) error {
			out.Close()
			Eventually(in.Outlet()).Should(BeClosed())
			return errRead
		})
		var value []iterator.Response
		expectReturns(func() {
			Expect(p.Exec(iterator.Request{}, &value).Error).To(MatchError(errRead))
			Expect(p.Close()).To(MatchError(errRead))
		})
	})
})
