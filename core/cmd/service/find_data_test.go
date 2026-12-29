// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// toolArgs returns the arguments with which the management tool starts a command of the
// contract, for an answer over the connection with the given ID.
func toolArgs(command []string, id string) []string {
	if command[0] == "send-data" {
		// The data itself is the answer.
		return append(command, "--stop", "/some/folder")
	}
	return append(command, "--answer", id)
}

// The specs of the older package cover the search. A search here would read the folders
// and the processes of this computer.
var _ = Describe("find-data", func() {
	It("Should be a hidden command that can answer the management tool", func() {
		cmd, rest := MustSucceed2(
			service.NewCmd().Find([]string{"find-data", "--answer", "-"}),
		)
		Expect(cmd.Name()).To(Equal("find-data"))
		Expect(cmd.Hidden).To(BeTrue())
		Expect(cmd.ParseFlags(rest)).To(Succeed())
		Expect(cmd.ValidateArgs(cmd.Flags().Args())).To(Succeed())
	})

	It("Should refuse a folder without the data of a Core", func() {
		cmd := service.NewCmd()
		cmd.SetArgs([]string{"find-data", GinkgoT().TempDir()})
		cmd.SetOut(GinkgoWriter)
		cmd.SetErr(GinkgoWriter)
		Expect(cmd.Execute()).
			To(MatchError(ContainSubstring("does not hold the data of a Core")))
	})
})

var _ = Describe("send-data", func() {
	It("Should print only why it failed, for the management tool", func() {
		cmd := service.NewCmd()
		folder := GinkgoT().TempDir()
		cmd.SetArgs([]string{"send-data", folder})
		var out, problem strings.Builder
		cmd.SetOut(&out)
		cmd.SetErr(&problem)
		Expect(cmd.Execute()).To(MatchError(validate.ErrValidation))
		Expect(
			problem.String(),
		).To(Equal(folder + " does not hold the data of a Core\n"))
		Expect(out.String()).To(BeEmpty())
	})
})

var _ = Describe("use-data", func() {
	DescribeTable("Should take a folder from a person only",
		func(args ...string) {
			cmd := service.NewCmd()
			cmd.SetArgs(append([]string{"use-data"}, args...))
			cmd.SetOut(GinkgoWriter)
			cmd.SetErr(GinkgoWriter)
			Expect(cmd.Execute()).To(MatchError(ContainSubstring("needs a folder")))
		},
		Entry("a person without one"),
		Entry("the tool with one", "/some/folder", "--answer", "-"),
	)
})
