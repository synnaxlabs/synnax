// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MigrateFolder", func() {
	It("Should keep the key, name, and parent, and give no project", func(
		ctx SpecContext,
	) {
		root := uuid.New()
		old := v0.Directory{Key: uuid.New(), Name: "valves", Parent: &root}
		Expect(MustSucceed(v1.MigrateFolder(ctx, old))).To(Equal(v1.Folder{
			Key: old.Key, Name: "valves", Parent: &root,
		}))
	})
})
