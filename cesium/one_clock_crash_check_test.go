// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("One clock crash check", func() {
	// Cesium on the old layout syncs nothing, so each crash image is empty. A profile
	// whose faults need a sync or a file to read fires none here, so the list holds no
	// such profile. A push runs 8 run keys for each profile, and a full sweep runs 32.
	for _, p := range []struct {
		name    string
		profile crash.Profile
	}{
		{"Strict", crash.Strict},
		{"FullDisk", crash.FullDisk},
	} {
		for key := range uint64(Sweep(8, 32)) {
			It(fmt.Sprintf("Should hold Visible, %s, run key %d", p.name, key),
				func(ctx SpecContext) {
					Expect(run(ctx, crash.Visible, p.profile, key, false)).To(Succeed())
				},
			)
		}
	}
})
