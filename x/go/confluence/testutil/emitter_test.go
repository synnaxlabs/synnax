// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

var _ = Describe("Emitter", func() {
	It("Should emit values at regular intervals", func(specCtx SpecContext) {
		e := &testutil.Emitter[int]{
			Interval: 1 * time.Millisecond,
			Emit:     func(context.Context) (int, error) { return 1, nil },
		}
		ctx, cancel := signal.WithTimeout(specCtx, 100*time.Millisecond)
		defer cancel()
		stream := NewStream[int](0)
		e.OutTo(stream)
		e.Flow(ctx, CloseOutputInletsOnExit())
		var received []int
		for v := range stream.Outlet() {
			received = append(received, v)
			runtime.Gosched()
		}
		Expect(received).To(HaveEach(1))
	})
	It("Should exit if the emitter returns an error", func(specCtx SpecContext) {
		exitedErr := errors.New("exited")
		e := &testutil.Emitter[int]{
			Interval: 1 * time.Millisecond,
			Emit: func(context.Context) (int, error) {
				return 1, exitedErr
			},
		}
		ctx, cancel := signal.WithTimeout(specCtx, 100*time.Millisecond)
		defer cancel()
		stream := NewStream[int](0)
		e.OutTo(stream)
		e.Flow(ctx, CloseOutputInletsOnExit())
		Expect(ctx.Wait()).To(MatchError(exitedErr))
		Expect(stream.Outlet()).To(BeClosed())
	})
})
