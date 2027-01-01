// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package held_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation/internal/held"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("Retry", func() {
	var (
		errHeld  = errors.New("another program holds the file")
		errOther = errors.New("the disk is full")
	)
	DescribeTable("Should call the operation again only while the file is held",
		func(results []error, calls int, want error) {
			made := 0
			err := held.Retry(held.Config{
				Held:     func(err error) bool { return errors.Is(err, errHeld) },
				Retries:  3,
				Interval: time.Millisecond,
			}, func() error {
				made++
				return results[made-1]
			})
			if want == nil {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(want))
			}
			Expect(made).To(Equal(calls))
		},
		Entry("a free file", []error{nil}, 1, nil),
		Entry("a file that gets free", []error{errHeld, errHeld, nil}, 3, nil),
		Entry("another error", []error{errOther}, 1, errOther),
		Entry("another error later", []error{errHeld, errOther}, 2, errOther),
		Entry("a file that stays held",
			[]error{errHeld, errHeld, errHeld, errHeld}, 4, errHeld),
	)
})
