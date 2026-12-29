// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("EnterFIPSMode", func() {
	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
	})

	It("Should do nothing when nothing sets the mode", func() {
		Expect(start.EnterFIPSMode()).To(Succeed())
	})

	It("Should do nothing when the setting is false", func() {
		viper.Set(start.FlagFIPS, false)
		Expect(start.EnterFIPSMode()).To(Succeed())
	})

	DescribeTable("Should refuse a setting that is not a boolean",
		func(value any) {
			viper.Set(start.FlagFIPS, value)
			Expect(start.EnterFIPSMode()).To(MatchError(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("--fips must be true or false")),
			)))
		},
		Entry("on", "on"),
		Entry("yes", "yes"),
		Entry("a list", []string{"true"}),
	)

	It("Should exit before the log file opens when the setting is wrong", func() {
		GinkgoT().Setenv("SYNNAX_FIPS", "on")
		log := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		session, _ := launchCore("--log-file-path", log)
		Eventually(session, 30*time.Second).Should(gexec.Exit(exit.Config))
		Expect(string(session.Err.Contents())).
			To(ContainSubstring(`--fips must be true or false, not "on"`))
		Expect(log).ToNot(BeAnExistingFile())
	})

	It("Should run a Core in the normal mode without the flag", func() {
		session, _, _ := startCore()
		Expect(string(session.Out.Contents())).ToNot(ContainSubstring("in FIPS mode"))
	})
})
