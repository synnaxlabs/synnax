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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("CancelOnClose", func() {
	var (
		end   chan struct{}
		cause error
		mw    freighter.Middleware
	)
	BeforeEach(func() {
		end = make(chan struct{})
		cause = errors.New("ended")
		mw = testutil.CancelOnClose(end, cause)
	})

	It(
		"Should return the error from next unchanged when end stays open",
		func(ctx SpecContext) {
			errNext := errors.New("next failed")
			_, err := mw.Exec(
				freighter.Context{Context: ctx},
				func(fCtx freighter.Context) (freighter.Context, error) {
					Expect(fCtx.Err()).ToNot(HaveOccurred())
					return fCtx, errNext
				},
			)
			Expect(err).To(Equal(errNext))
		},
	)

	It(
		"Should return a nil error when next succeeds and end stays open",
		func(ctx SpecContext) {
			Expect(mw.Exec(
				freighter.Context{Context: ctx},
				func(fCtx freighter.Context) (freighter.Context, error) {
					return fCtx, nil
				},
			)).Error().ToNot(HaveOccurred())
		},
	)

	It(
		"Should cancel the request with cause and return cause when end closes",
		func(ctx SpecContext) {
			_, err := mw.Exec(
				freighter.Context{Context: ctx},
				func(fCtx freighter.Context) (freighter.Context, error) {
					close(end)
					<-fCtx.Done()
					Expect(context.Cause(fCtx)).To(MatchError(cause))
					return fCtx, fCtx.Err()
				},
			)
			Expect(err).To(MatchError(cause))
		},
	)
})
