// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	. "github.com/onsi/ginkgo/v2"
	apisymbol "github.com/synnaxlabs/synnax/pkg/api/schematic/symbol"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
)

var _ = Describe("Cursor", func() {
	apitestutil.ItChecksCursorName("symbol", func(name string) error {
		return apisymbol.RetrieveRequest{
			After: &apisymbol.Cursor{Name: &name},
		}.Validate()
	})
})
