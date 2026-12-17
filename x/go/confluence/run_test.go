// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confluence_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("Run", func() {
	Describe("LinearTransform", func() {
		var (
			in, out *Stream[int]
			t       *LinearTransform[int, int]
		)
		BeforeEach(func() {
			in, out = NewStream[int](1), NewStream[int](1)
			t = &LinearTransform[int, int]{
				Transform: func(_ context.Context, v int) (int, bool, error) {
					return v * v, v != 0, nil
				},
			}
			t.InFrom(in)
			t.OutTo(out)
		})
		It("Should transform values and close its output when its input closes",
			func(ctx SpecContext) {
				in.Inlet() <- 3
				in.Close()
				Expect(t.Run(ctx)).To(Succeed())
				Expect(out.Outlet()).To(Receive(Equal(9)))
				Eventually(out.Outlet()).Should(BeClosed())
			})
		It(
			"Should send no value when the transform returns false",
			func(ctx SpecContext) {
				in.Inlet() <- 0
				in.Close()
				Expect(t.Run(ctx)).To(Succeed())
				Eventually(out.Outlet()).Should(BeClosed())
			},
		)
		It(
			"Should return the cause of ctx and close its output",
			func(ctx SpecContext) {
				stopped := errors.New("stopped")
				cCtx, cancel := context.WithCancelCause(ctx)
				cancel(stopped)
				Expect(t.Run(cCtx)).To(MatchError(stopped))
				Eventually(out.Outlet()).Should(BeClosed())
			},
		)
	})

	Describe("UnarySink", func() {
		It("Should return the first error of Sink", func(ctx SpecContext) {
			in := NewStream[int](1)
			failed := errors.New("failed")
			s := &UnarySink[int]{
				Sink: func(context.Context, int) error { return failed },
			}
			s.InFrom(in)
			in.Inlet() <- 1
			Expect(s.Run(ctx)).To(MatchError(failed))
		})
	})
})
