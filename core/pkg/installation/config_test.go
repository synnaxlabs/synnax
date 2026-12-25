// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

var _ = Describe("ConsoleUpdates", func() {
	DescribeTable("Should be on only for a boolean that is true",
		func(config string, on bool) {
			path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			Expect(os.WriteFile(path, []byte(config), 0o600)).To(Succeed())
			Expect(installation.ConsoleUpdates(path)).To(Equal(on))
		},
		Entry("true", "listen: localhost:9090\nconsole-updates: true\n", true),
		Entry("a key in capital letters", "Console-Updates: true\n", true),
		Entry("false", "console-updates: false\n", false),
		Entry("no key", "listen: localhost:9090\n", false),
		Entry("no value", "console-updates:\n", false),
		Entry("text", "console-updates: \"true\"\n", false),
		Entry("a word that old YAML reads as true", "console-updates: yes\n", false),
		Entry("a number", "console-updates: 1\n", false),
		Entry("a list", "console-updates: [true]\n", false),
		Entry("the key of another part", "listen:\n  console-updates: true\n", false),
		Entry("the key twice", "console-updates: true\nconsole-updates: true\n", false),
		Entry("the key in two forms",
			"console-updates: true\nConsole-Updates: false\n", false),
		Entry("text that is not YAML", "console-updates: true\nlisten: [\n", false),
		Entry("a list of keys", "- console-updates: true\n", false),
		Entry("no content", "", false),
	)

	It("Should be off when it cannot read the file", func() {
		dir := GinkgoT().TempDir()
		Expect(installation.ConsoleUpdates(filepath.Join(dir, "none"))).To(BeFalse())
		Expect(installation.ConsoleUpdates(dir)).To(BeFalse())
		Expect(installation.ConsoleUpdates("")).To(BeFalse())
	})
})
