// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/oracle/plugin/cpp/pb"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("C++ PB Plugin containers", func() {
	It("Should translate each item of a list and each value of a map", func() {
		ExpectGolden("testdata/containers", pb.New(pb.DefaultOptions()))
	})
})
