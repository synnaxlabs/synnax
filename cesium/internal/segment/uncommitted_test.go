// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Uncommitted", func() {
	var (
		fs     xfs.FS
		budget *segment.Budget
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		budget = MustSucceed(segment.NewBudget(4, 4, goExec))
	})
	open := func(c segment.Config, name string) (*segment.Handle, *segment.Writer) {
		GinkgoHelper()
		h := MustSucceed(budget.CreateHeld(fs, name))
		return h, MustSucceed(segment.NewWriter(h, c))
	}
	fixed := pattern(3*segment.BlockSize + 40)
	variable, starts := samples(
		10,
		3*segment.BlockSize,
		7,
		segment.BlockSize-40,
		5,
		600,
		2*segment.BlockSize,
	)

	DescribeTable(
		"Should read back the written bytes past the last commit, across the trailers "+
			"between blocks",
		func(c segment.Config, stream []byte, cut int64) {
			h, w := open(c, "uncommitted.seg")
			Expect(w.Write(stream[:cut])).To(Succeed())
			w.Commit()
			Expect(w.Write(stream[cut:])).To(Succeed())
			buf := make([]byte, 0, 8)
			Expect(w.Uncommitted(buf)).To(Equal(stream[cut:]))
			Expect(h.Close()).To(Succeed())
		},
		Entry("fixed density, from the start", cfg, fixed, int64(0)),
		Entry("fixed density, from inside a block", cfg, fixed, int64(4000)),
		Entry(
			"fixed density, with nothing past the commit",
			cfg,
			fixed,
			int64(len(fixed)),
		),
		Entry("variable density, from a later sample", varCfg, variable, starts[2]),
	)
})
