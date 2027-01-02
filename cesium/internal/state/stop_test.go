// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The stop of Run", func() {
	It("Should close Done once Run returns", func(ctx SpecContext) {
		s := MustSucceed(state.Open(config(&appended{}), head(1, 1)))
		runCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- s.Run(runCtx) }()
		Consistently(s.Done()).ShouldNot(BeClosed())
		cancel()
		Eventually(ran).Should(Receive(BeNil()))
		Expect(s.Done()).To(BeClosed())
	})

	It("Should run the requests that come after the context of Run ends until After "+
		"closes, then refuse new ones", func(ctx SpecContext) {
		after := make(chan struct{})
		cfg := config(&appended{})
		cfg.After = after
		s := MustSucceed(state.Open(cfg, head(1, 1)))
		runCtx, cancel := context.WithCancel(ctx)
		cancel()
		ran := make(chan error, 1)
		go func() { ran <- s.Run(runCtx) }()
		Expect(s.Settle()).To(Succeed())
		Consistently(s.Done()).ShouldNot(BeClosed())
		Expect(s.Settle()).To(Succeed())
		close(after)
		Eventually(ran).Should(Receive(BeNil()))
		Expect(s.Settle()).To(MatchError(ContainSubstring("state is closed")))
	})

	It("Should return its error at once when a step fails the state", func(
		ctx SpecContext,
	) {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		runCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- s.Run(runCtx) }()
		Expect(s.Durable(5, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Eventually(ran).Should(Receive(MatchError(
			ContainSubstring("entry 5 follows entry 9"),
		)))
	})
})
