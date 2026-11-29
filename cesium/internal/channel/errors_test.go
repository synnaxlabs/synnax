// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Errors", func() {
	Describe("NewNotFoundError", func() {
		It("Should return an error with the correct message", func() {
			err := channel.NewNotFoundError(1)
			Expect(err).To(MatchError(channel.ErrNotFound))
			Expect(err).To(MatchError(ContainSubstring("channel with key 1 not found")))
		})
	})

	Describe("Wrap", func() {
		It("Should return nil when the error is nil", func() {
			Expect(channel.Wrap(1, nil)).To(Succeed())
		})
		It("Should name the channel by its key in the error text", func() {
			Expect(channel.Wrap(5, errors.New("bad error"))).
				To(MatchError("channel <5>: bad error"))
		})
		It("Should carry the key of the channel through outer wraps", func() {
			err := errors.Wrap(channel.Wrap(5, errors.New("bad error")), "write")
			Expect(MustBeOk(errors.AsType[channel.Error](err)).Key).
				To(Equal(channel.Key(5)))
		})
		It("Should unwrap to its cause", func() {
			cause := errors.New("bad error")
			err := channel.Wrap(5, cause)
			Expect(errors.UnwrapOnce(err)).To(BeIdenticalTo(cause))
			Expect(err).To(MatchError(cause))
		})
	})

	Describe("NewErrorWrapper", func() {
		It("Should return an error with the correct message", func() {
			ch := channel.Channel{Key: 1, Name: "foo"}
			Expect(
				channel.NewErrorWrapper(ch)(errors.Newf("bad error")),
			).To(MatchError(ContainSubstring("channel <1>: bad error")))
		})
		It("Should return nil if the error is nil", func() {
			ch := channel.Channel{Key: 1, Name: "foo"}
			Expect(channel.NewErrorWrapper(ch)(nil)).To(Succeed())
		})
	})
})
