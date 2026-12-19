// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pinning_test checks that Gorp indexes do not pin memory. Its binary records
// every allocation, so these specs live apart from the Gorp suite.
package pinning_test

import (
	"flag"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
)

// TestMain sets the memory profile rate once, before any spec runs, as the runtime
// package asks.
func TestMain(m *testing.M) {
	if err := flag.Set("test.memprofilerate", "1"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestPinning(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Pinning Suite", testutil.SuiteConfig())
}

var _ = testutil.ShouldNotLeakGoroutinesPerSpec()
