// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package update_test

import (
	"bytes"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Update under a hold", func() {
	BeforeEach(func() {
		GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
		Expect(installation.WriteHold(installation.StateDir(), installation.Hold{
			User:      "Operator",
			Created:   telem.NewTimeStamp(time.Now()),
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
	})

	DescribeTable("Should refuse before it changes a file", func(args ...string) {
		cmd := update.NewCmd(release.Config{})
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs(args)
		Expect(
			cmd.Execute(),
		).To(MatchError(HavePrefix("Operator stopped the Core on ")))
	},
		Entry("a file", "--file", filepath.Join("missing", "synnax.exe")),
		Entry("a release", "0.61.0"),
	)
})
