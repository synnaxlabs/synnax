// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	. "github.com/onsi/ginkgo/v2"
	apilineplot "github.com/synnaxlabs/synnax/pkg/api/lineplot"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
)

var _ = Describe("Cursor", func() {
	apitestutil.ItChecksCursorName("line plot", func(name string) error {
		return apilineplot.RetrieveRequest{
			After: &apilineplot.Cursor{Name: &name},
		}.Validate()
	})
})
