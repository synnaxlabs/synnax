// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/versions"
)

var _ = Describe("Migrations", func() {
	// Applied migrations are tracked by key, so renaming or reordering an entry
	// re-runs or skips it on stores that already migrated. The chain is pinned
	// verbatim; extend it for a new version, never edit shipped entries.
	It("Should pin the migration chain keys in order", func() {
		Expect(lo.Map(
			versions.NewMigrations(versions.MigrationsConfig{}),
			func(m gorp.Migration, _ int) string { return m.Key() },
		)).To(Equal([]string{
			"normalize_keys",
			"range_groups_1",
			"msgpack_to_orc",
			"range_color_nullable",
			"v61_range_shape",
			"v61_range_parent_labels",
			"v61_range_parent_cycles",
			"v62_color_alpha_byte",
			"v63_color_ref",
			"v64_range_origin",
		}))
	})
})
