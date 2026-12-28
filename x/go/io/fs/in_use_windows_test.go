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
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
)

var _ = Describe("A file that another program does not share", func() {
	var path string
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "file")
		Expect(os.WriteFile(path, []byte("content"), xfs.UserRW)).To(Succeed())
	})

	It("Should be in use until its release", func() {
		release := HoldAlone(path)
		inUse := func(err error) bool { return xfs.IsInUse(err) }
		Expect(os.ReadFile(filepath.Clean(path))).Error().
			To(MatchError(inUse, "xfs.IsInUse"))
		Expect(os.OpenInRoot(filepath.Dir(path), "file")).Error().To(
			MatchError(func(err error) bool {
				return inUse(errors.Wrap(err, "failed to open the file"))
			}, "xfs.IsInUse"),
		)
		release()
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("content"))
	})

	It("Should open after its release", func() {
		release := HoldAlone(path)
		var calls int
		Expect(xfs.RetryInUse(func() ([]byte, error) {
			calls++
			if calls == 3 {
				release()
			}
			return os.ReadFile(filepath.Clean(path))
		})).To(BeEquivalentTo("content"))
		Expect(calls).To(Equal(3))
	})

	It("Should return the error when nothing releases it", func() {
		HoldAlone(path)
		Expect(xfs.RetryInUse(func() ([]byte, error) {
			return os.ReadFile(filepath.Clean(path))
		})).Error().To(MatchError(xfs.IsInUse, "xfs.IsInUse"))
	})
})
