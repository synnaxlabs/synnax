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
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// fakeCore is the variable that makes the test binary a fake Core. The fake Core
	// prints its value as an error, except for these two.
	fakeCore = "SYNNAX_FAKE_CORE"
	succeeds = "succeeds"
	hangs    = "hangs"
)

func TestMain(m *testing.M) {
	if answer, ok := os.LookupEnv(fakeCore); ok {
		cancelAsFakeCore(answer)
	}
	os.Exit(m.Run())
}

func cancelAsFakeCore(answer string) {
	if args := os.Args[1:]; !slices.Equal(args, []string{"update", "cancel"}) {
		answer = fmt.Sprintf("Error: wrong arguments %q", args)
	}
	switch answer {
	case succeeds:
		os.Exit(0)
	case hangs:
		time.Sleep(time.Minute)
	default:
		if _, err := fmt.Fprintln(os.Stderr, answer); err != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func TestLaunch(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Launch Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
