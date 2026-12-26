// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package fs_test

import (
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"golang.org/x/sys/windows"
)

var _ = Describe("IsDiskFull", func() {
	DescribeTable("Should find a full disk", func(err error, full bool) {
		Expect(xfs.IsDiskFull(err)).To(Equal(full))
	},
		Entry("in no error", nil, false),
		Entry("in the error of a write", windows.ERROR_DISK_FULL, true),
		Entry("in the error of a file handle", windows.ERROR_HANDLE_DISK_FULL, true),
		Entry(
			"in a wrapped write error",
			errors.Wrap(
				&os.PathError{
					Op:   "write",
					Path: "data",
					Err:  windows.ERROR_DISK_FULL,
				},
				"failed to open the data",
			),
			true,
		),
		Entry(
			"in another write error",
			&os.PathError{Err: windows.ERROR_ACCESS_DENIED},
			false,
		),
	)
})
