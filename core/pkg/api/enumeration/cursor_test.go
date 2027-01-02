// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	. "github.com/onsi/ginkgo/v2"
	apienumeration "github.com/synnaxlabs/synnax/pkg/api/enumeration"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
)

var _ = Describe("Cursor", func() {
	apitestutil.ItChecksCursorName("enumeration", func(name string) error {
		return apienumeration.RetrieveRequest{
			After: &apienumeration.Cursor{Name: &name},
		}.Validate()
	})
})
