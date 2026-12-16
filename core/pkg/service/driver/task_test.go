// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"context"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("StopIn", func() {
	It("Should return the error of the stop", func(ctx SpecContext) {
		var g sync.WaitGroup
		errStop := errors.New("stop failed")
		Expect(driver.StopIn(ctx, &g, func() error { return errStop })).
			To(MatchError(errStop))
		g.Wait()
	})

	It("Should leave the stop to the group when ctx ends first", func(
		ctx SpecContext,
	) {
		var (
			g        sync.WaitGroup
			release  = make(chan struct{})
			finished = make(chan struct{})
			errLimit = errors.New("out of time")
		)
		stopCtx, cancel := context.WithCancelCause(ctx)
		cancel(errLimit)
		Expect(driver.StopIn(stopCtx, &g, func() error {
			<-release
			close(finished)
			return nil
		})).To(MatchError(errLimit))
		Expect(finished).ToNot(BeClosed())
		close(release)
		g.Wait()
		Expect(finished).To(BeClosed())
	})
})
