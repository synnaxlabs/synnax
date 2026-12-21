// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package good

import (
	"strconv"
	"testing"

	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

func openBenchFixture() int {
	Expect(1).To(Equal(1))
	return MustSucceed(strconv.Atoi("1"))
}

func BenchmarkFixture(b *testing.B) {
	for b.Loop() {
		openBenchFixture()
	}
}
