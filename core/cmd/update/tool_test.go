// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package update_test

import (
	"bufio"
	"encoding/json/v2"
	"io"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/update"
	"github.com/synnaxlabs/synnax/pkg/release"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The management tool", func() {
	var contract struct {
		CoreCommands []string `json:"core_commands"`
		Windows      struct {
			Commands []string `json:"commands"`
		} `json:"windows"`
	}
	BeforeEach(func() {
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../testdata/manager/requests.json")),
			&contract,
		)).To(Succeed())
	})
	// expectKnown checks that `synnax update` takes args.
	expectKnown := func(args ...string) {
		GinkgoHelper()
		cmd, rest := MustSucceed2(update.NewCmd(release.Config{}).Find(args))
		Expect(cmd.ParseFlags(rest)).To(Succeed(), "%v", args)
		Expect(cmd.ValidateArgs(cmd.Flags().Args())).To(Succeed(), "%v", args)
	}

	It("Should know each command that the Core can start", func() {
		Expect(contract.CoreCommands).To(HaveLen(4))
		for _, line := range contract.CoreCommands {
			expectKnown(strings.Fields(strings.TrimPrefix(line, "update "))...)
		}
	})

	It("Should know each command that the tool can start", func() {
		checked := 0
		for _, line := range contract.Windows.Commands {
			line, ok := strings.CutPrefix(line, "update ")
			if !ok {
				continue
			}
			expectKnown(append(strings.Fields(line), "--answer", "id")...)
			checked++
		}
		Expect(checked).To(Equal(8))
	})

	DescribeTable("Should not show its flag in the help", func(args ...string) {
		cmd, _ := MustSucceed2(update.NewCmd(release.Config{}).Find(args))
		Expect(cmd.Flags().Lookup("answer").Hidden).To(BeTrue())
	},
		Entry("update"),
		Entry("cancel", "cancel"),
		Entry("retry", "retry"),
		Entry("undo", "undo"),
	)

	DescribeTable("Should get the result of a command",
		func(want string, args ...string) {
			if _, installed, err := service.Lookup(); installed || err != nil {
				Skip("this computer has a Core service")
			}
			tool, stdin, id := connect()
			cmd := update.NewCmd(release.Config{})
			cmd.SetIn(stdin)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append(args, "--answer", id))
			Expect(cmd.Execute()).To(MatchError(want))
			Expect(bufio.NewReader(tool).ReadString('\n')).To(Equal(want + "\n"))
		},
		Entry("a file by its path",
			"The management tool sends a file, and not its path.",
			"--file", "missing"),
		Entry("a file with no service",
			"the Core service is not installed", "--file", "-"),
		Entry("a release with no service",
			"the Core service is not installed", "0.64.0"),
		Entry("an undo with no service",
			"the Core service is not installed", "undo", "--yes"),
		Entry("a retry with no service",
			"the Core service is not installed", "retry"),
	)
})
