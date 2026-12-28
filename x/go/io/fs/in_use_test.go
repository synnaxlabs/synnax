// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
)

var _ = Describe("RetryInUse", func() {
	It("Should return any other error at once", func() {
		var calls int
		Expect(xfs.RetryInUse(func() (*os.File, error) {
			calls++
			return os.Open(filepath.Join(GinkgoT().TempDir(), "missing"))
		})).Error().To(MatchError(os.ErrNotExist))
		Expect(calls).To(Equal(1))
	})

	It("Should return a value at once", func() {
		var calls int
		Expect(xfs.RetryInUse(func() (string, error) {
			calls++
			return "value", nil
		})).To(Equal("value"))
		Expect(calls).To(Equal(1))
	})
})

var _ = Describe("IsInUse", func() {
	DescribeTable("Should be false for", func(err error) {
		Expect(xfs.IsInUse(err)).To(BeFalse())
	},
		Entry("no error", nil),
		Entry("a missing file", &os.PathError{Err: os.ErrNotExist}),
	)
})
