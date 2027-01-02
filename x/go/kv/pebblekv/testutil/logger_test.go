// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
)

var _ = Describe("NewNoopLogger", func() {
	It("Should drop an info event", func() {
		Expect(func() { NewNoopLogger().Infof("opened %s", "a") }).ToNot(Panic())
	})

	DescribeTable("Should panic on an event that a spec must not miss",
		func(log func()) { Expect(log).To(PanicWith("pebble: failed a")) },
		Entry("an error", func() { NewNoopLogger().Errorf("failed %s", "a") }),
		Entry("a fatal error", func() { NewNoopLogger().Fatalf("failed %s", "a") }),
	)
})
