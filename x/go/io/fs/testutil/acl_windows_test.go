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
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
)

var _ = Describe("SetDACL and AllowedSIDs", func() {
	It("Should set and read the access that a file inherits", func() {
		dir := GinkgoT().TempDir()
		file := filepath.Join(dir, "file")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		Expect(AllowedSIDs(file)).ToNot(ContainElement(EveryoneSID))
		SetDACL(dir, "D:(A;OICI;FA;;;WD)")
		Expect(AllowedSIDs(dir)).To(ContainElement(EveryoneSID))
		Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
	})
})
