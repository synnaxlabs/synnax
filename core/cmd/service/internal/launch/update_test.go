// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("UpdateArgs", func() {
	It("Should return the command of an update now, and of one that waits", func() {
		Expect(launch.UpdateArgs("0.64.0", false)).
			To(Equal([]string{"update", "0.64.0", "--detached"}))
		Expect(launch.UpdateArgs("0.64.0-rc.1", true)).
			To(Equal([]string{"update", "0.64.0-rc.1", "--detached", "--when-idle"}))
	})

	DescribeTable("Should let no other text reach the command",
		func(to string) {
			for _, whenIdle := range []bool{false, true} {
				args, err := launch.UpdateArgs(to, whenIdle)
				Expect(args).To(BeNil())
				Expect(err).To(MatchError("the version is not one of a release"))
				Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
			}
		},
		Entry("a flag with a file", "--file=/tmp/x"),
		Entry("a short flag", "-h"),
		Entry("a version and a flag", "0.64.0 --file=/tmp/x"),
		Entry("a version in quotes", `"0.64.0"`),
		Entry("a path", `C:\Users\Public\synnax.exe`),
		Entry("a URL", "https://example.com/synnax"),
		Entry("another command", "undo"),
		Entry("two lines", "0.64.0\n--file=/tmp/x"),
		Entry("a zero byte", "0.64.0\x00"),
		Entry("a tag", "v0.64.0"),
		Entry("nothing", ""),
	)
})
