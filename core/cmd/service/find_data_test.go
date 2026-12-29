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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service"
	. "github.com/synnaxlabs/x/testutil"
)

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

	It("Should take no folder", func() {
		cmd := service.NewCmd()
		cmd.SetArgs([]string{"find-data", "/some/folder"})
		cmd.SetOut(GinkgoWriter)
		cmd.SetErr(GinkgoWriter)
		Expect(cmd.Execute()).To(MatchError(ContainSubstring("unknown command")))
	})
})
