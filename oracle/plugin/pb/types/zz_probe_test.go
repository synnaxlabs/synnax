// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/oracle/plugin/pb/types"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Probe", func() {
	It("probe", func() {
		loader := NewMockFileLoader()
		src, _ := os.ReadFile("/tmp/bh_probe.oracle")
		resp := MustGenerate(
			string(src),
			"thing",
			loader,
			types.New(types.DefaultOptions()),
		)
		for _, f := range resp.Files {
			fmt.Println(f.Path)
			fmt.Println(string(f.Content))
		}
	})
})
