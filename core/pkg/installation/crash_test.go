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
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OpenCrashLog", func() {
	const text = "panic: the test process crashed"
	var path string
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), installation.CrashLogFile)
	})

	// crash starts a process that opens the crash log at path and panics.
	crash := func(ctx SpecContext) {
		GinkgoHelper()
		cmd := exec.CommandContext(ctx, MustSucceed(os.Executable()))
		cmd.Env = append(os.Environ(), crashLogEnv+"="+path)
		out, err := cmd.CombinedOutput()
		Expect(MustBeOk(errors.AsType[*exec.ExitError](err)).ExitCode()).To(Equal(2))
		Expect(string(out)).To(ContainSubstring(text))
	}

	It("Should add the text of each crash to the file", func(ctx SpecContext) {
		Expect(os.WriteFile(path, []byte("an old crash\n"), 0o600)).To(Succeed())
		crash(ctx)
		Expect(string(MustSucceed(os.ReadFile(filepath.Clean(path))))).
			To(And(HavePrefix("an old crash\n"), ContainSubstring(text)))
	})

	It("Should start a large file again", func(ctx SpecContext) {
		Expect(os.WriteFile(path, nil, 0o600)).To(Succeed())
		Expect(os.Truncate(path, 11<<20)).To(Succeed())
		crash(ctx)
		Expect(
			string(MustSucceed(os.ReadFile(filepath.Clean(path)))),
		).To(HavePrefix(text))
	})

	It("Should fail when the folder does not exist", func() {
		Expect(installation.OpenCrashLog(filepath.Join(path, "missing"))).
			To(MatchError(os.ErrNotExist))
	})
})
