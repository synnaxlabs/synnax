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
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("AppendGate", func() {
	var (
		gate *store.AppendGate
		// stop stops the engine of gate, which closes it.
		stop func()
	)
	BeforeEach(func() {
		e, _ := MustSucceed2(store.OpenEngine(
			&store.EngineConfig{
				RootConfig: recovery.RootConfig{
					FS:               xfs.NewMem(),
					Clock:            xtime.Real,
					Random:           rand.NewPCG(1, 2),
					Executor:         func(f func()) { go f() },
					IdentityStore:    func(uint64) error { return nil },
					LogFileSize:      log.MinFileSizeAt(log.MinDeleteReserve),
					LogDeleteReserve: log.MinDeleteReserve,
				},
				ErrorHandler: func(error) {},
				ClearHandler: func(error) {},
			},
			nil,
		))
		gate = e.Appends
		stop = StartRun(func(ctx context.Context) error {
			return e.Run(ctx, store.Background{
				Segment:       func(channel.Key, state.Segment) {},
				Start:         func(context.Context) func() { return func() {} },
				RemoveDeleted: func(context.Context) {},
			})
		})
		Eventually(e.Ready).Should(BeClosed())
	})

	Describe("Bind", func() {
		It("Should end the ctx at the close, and not before", func(ctx SpecContext) {
			bound, release := gate.Bind(ctx)
			defer release()
			Expect(bound.Err()).ToNot(HaveOccurred())
			Expect(gate.ClosingStarted()).To(BeFalse())
			stop()
			Expect(gate.ClosingStarted()).To(BeTrue())
			Eventually(bound.Done()).Should(BeClosed())
			Expect(ctx.Err()).ToNot(HaveOccurred())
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
