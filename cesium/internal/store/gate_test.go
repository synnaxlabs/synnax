// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/store"
	xfs "github.com/synnaxlabs/x/io/fs"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("AppendGate", func() {
	var (
		gate *store.AppendGate
		// stop stops the engine of gate, which closes it.
		stop func()
	)
	BeforeEach(func() {
		var e *store.Engine
		e, stop = openEngine(xfs.NewMem(), xtime.Real)
		gate = e.Appends
	})

	Describe("Bind", func() {
		It("Should end the ctx at the close, and not before", func(ctx SpecContext) {
			bound, release := gate.Bind(ctx)
			defer release()
			Expect(bound.Err()).To(Succeed())
			Expect(gate.ClosingStarted()).To(BeFalse())
			stop()
			Expect(gate.ClosingStarted()).To(BeTrue())
			Eventually(bound.Done()).Should(BeClosed())
			Expect(ctx.Err()).To(Succeed())
		})

		It("Should end a ctx that it binds after the close", func(ctx SpecContext) {
			stop()
			bound, release := gate.Bind(ctx)
			defer release()
			Eventually(bound.Done()).Should(BeClosed())
		})

		It("Should end the ctx at its release", func(ctx SpecContext) {
			bound, release := gate.Bind(ctx)
			release()
			Expect(bound.Done()).To(BeClosed())
			Expect(gate.ClosingStarted()).To(BeFalse())
		})

		It("Should end the ctx with the one that it binds", func(ctx SpecContext) {
			parent, cancel := context.WithCancel(ctx)
			bound, release := gate.Bind(parent)
			defer release()
			cancel()
			Eventually(bound.Done()).Should(BeClosed())
		})
	})
})
