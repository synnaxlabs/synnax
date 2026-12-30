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
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Live", func() {
	// own returns the state of a Core in this process.
	own := func() installation.State {
		GinkgoHelper()
		dir := GinkgoT().TempDir()
		r := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:     dir,
			Version: "0.63.0",
		}))
		state := MustSucceed(installation.ReadState(dir))
		r.Close(nil)
		return *state
	}

	It("Should be true while the process runs", func() {
		Expect(own().Live()).To(BeTrue())
	})

	It("Should be false when another process has the ID", func() {
		state := own()
		state.Started--
		Expect(state.Live()).To(BeFalse())
	})

	It("Should be false after the process ends", func(ctx SpecContext) {
		cmd := exec.CommandContext(ctx, MustSucceed(os.Executable()), "-test.run=^$")
		Expect(cmd.Run()).To(Succeed())
		state := own()
		state.Process = uint32(cmd.Process.Pid)
		Expect(state.Live()).To(BeFalse())
	})

	It("Should be false while the process ends", func(ctx SpecContext) {
		state := own()
		program := MustSucceed(os.Executable())
		for range 20 {
			cmd := exec.CommandContext(ctx, program, "-test.run=^$")
			Expect(cmd.Start()).To(Succeed())
			state.Process = uint32(cmd.Process.Pid)
			ended := make(chan error, 1)
			go func() { ended <- cmd.Wait() }()
			for running := true; running; {
				Expect(state.Live()).To(BeFalse())
				select {
				case err := <-ended:
					Expect(err).ToNot(HaveOccurred())
					running = false
				default:
				}
			}
		}
	})
})
