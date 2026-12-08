// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package purge_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Purge beside a skipped directory", func() {
	It("Should purge another channel, leave the empty skipped directory out of the "+
		"list, and purge it by its key", func(ctx SpecContext) {
		dir := createKept(ctx)
		skipped := filepath.Join(dir, "cesium", "77")
		Expect(os.Mkdir(skipped, 0o700)).To(Succeed())
		Expect(MustSucceed(runPurge(dir, "12"))).
			To(ContainSubstring("Removed the data of channel 12."))
		Expect(MustSucceed(runPurge(dir))).To(SatisfyAll(
			ContainSubstring("No channel holds data without a channel record."),
			Not(MatchRegexp(`(?m)^77 `)),
			Not(MatchRegexp(`(?m)^12 `)),
		))
		Expect(MustSucceed(runPurge(dir, "77"))).
			To(ContainSubstring("Removed the data of channel 77."))
		Expect(skipped).ToNot(BeAnExistingFile())
		Expect(MustSucceed(runPurge(dir))).
			To(ContainSubstring("No channel holds data without a channel record."))
	})
})
