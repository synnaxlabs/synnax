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
	"fmt"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/installation"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// crashLogEnv makes the test binary open the crash log at its value, and then crash.
const crashLogEnv = "SYNNAX_TEST_CRASH_LOG"

func TestMain(m *testing.M) {
	versiontest.RunBinary()
	if path := os.Getenv(crashLogEnv); path != "" {
		if err := installation.OpenCrashLog(path); err != nil {
			if _, printErr := fmt.Fprintln(os.Stderr, err); printErr != nil {
				os.Exit(2)
			}
			os.Exit(1)
		}
		panic("the test process crashed")
	}
	os.Exit(m.Run())
}

// readSample returns a file that the specs of the management tool read too.
func readSample(name string) []byte {
	GinkgoHelper()
	folder := MustSucceed(os.OpenRoot("../../testdata/manager"))
	sample := MustSucceed(folder.ReadFile(name))
	Expect(folder.Close()).To(Succeed())
	return sample
}

func TestInstallation(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Installation Suite", SuiteConfig())
}

// matchMark matches an error that wraps or carries the mark target.
func matchMark(target error) types.GomegaMatcher {
	return MatchError(func(err error) bool {
		return errors.Is(err, target)
	}, target.Error())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
