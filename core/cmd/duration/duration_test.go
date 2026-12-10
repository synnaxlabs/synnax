// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package duration_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/pflag"
	"github.com/synnaxlabs/synnax/cmd/duration"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Duration", func() {
	DescribeTable("Parse",
		func(text string, expected time.Duration) {
			Expect(MustSucceed(duration.Parse(text))).To(Equal(expected))
		},
		Entry("text with spaces", "1h 30m", 90*time.Minute),
		Entry("days", "2d", 48*time.Hour),
		Entry("a Go duration", "1h30m0s", 90*time.Minute),
		Entry("a fractional Go duration", "2.5s", 2500*time.Millisecond),
		Entry("an integer count of nanoseconds", "5000", 5*time.Microsecond),
		Entry("empty text as unset", "", time.Duration(0)),
	)

	It("Should reject text that is not a duration", func() {
		Expect(duration.Parse("soon")).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("AddFlag", func() {
		It("Should read the default and a set value as text", func() {
			flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
			duration.AddFlag(flags, "timeout", 2500*time.Millisecond, "")
			timeout := flags.Lookup("timeout")
			Expect(duration.Parse(timeout.Value.String())).
				To(Equal(2500 * time.Millisecond))
			Expect(flags.Parse([]string{"--timeout", "1h 30m"})).To(Succeed())
			Expect(duration.Parse(timeout.Value.String())).To(Equal(90 * time.Minute))
		})

		It("Should reject a set value that is not a duration", func() {
			flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
			duration.AddFlag(flags, "timeout", time.Second, "")
			Expect(flags.Parse([]string{"--timeout", "soon"})).
				To(MatchError(ContainSubstring("soon")))
		})
	})
})
