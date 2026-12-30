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
	"github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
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
			"msgpack_to_orc",
			"v55_lift_typed_schematic",
			"v57_drop_node_measured",
			"v58_scale_geometry",
			"v58_type_element_configs",
			"v59_positive_scale",
			"v60_add_read_back_state",
			"v61_add_group",
			"v61_schematic_group_membership",
			"v61_schematic_owner",
			"v62_schematic_delete_snapshots",
			"v62_byte_precision",
			"v62_color_bytes_configs_on_nodes",
			"v62_require_name",
			"v63_color_ref",
			"v63_trim_names",
		}))
	})
})
