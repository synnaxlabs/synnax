// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older_test

import (
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
)

var _ = Describe("Interrupt on macOS", func() {
	It("Should say what to do for the Core of another user", func() {
		// The first process belongs to root, and takes no signal from a person.
		Expect(older.Interrupt(1)).
			To(MatchError(ContainSubstring("another user or sudo started the older Core")))
	})

	It("Should do nothing for a Core that is gone", func() {
		cmd := exec.Command("true")
		Expect(cmd.Run()).To(Succeed())
		Expect(older.Interrupt(uint32(cmd.Process.Pid))).To(Succeed())
	})
})
