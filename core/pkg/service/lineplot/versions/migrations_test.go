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
	"github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
)

var _ = Describe("Migrations", func() {
	// Applied migrations are tracked by key, so renaming or reordering an entry
	// re-runs or skips it on stores that already migrated. The chain is pinned
	// verbatim; extend it for a new version, never edit shipped entries.
	It("Should pin the migration chain keys in order", func() {
		Expect(lo.Map(
			versions.Migrations,
			func(m gorp.Migration, _ int) string { return m.Key() },
		)).To(Equal([]string{
			"normalize_keys",
			"msgpack_to_orc",
			"v55_lift_typed_lineplot",
			"v58_custom_range",
			"v59_line_reduction",
			"v61_lineplot_ranger_refs",
			"v61_min_line_stroke_width",
			"v61_lineplot_group_membership",
			"v61_lineplot_owner",
			"v62_lineplot_delete_range_owned",
			"v62_lineplot_drop_range",
			"v62_color_alpha_byte",
			"v62_require_name",
			"v63_lineplot_range_compare",
			"v63_trim_names",
		}))
	})
})
