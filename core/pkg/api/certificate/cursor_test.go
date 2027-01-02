// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	. "github.com/onsi/ginkgo/v2"
	apicertificate "github.com/synnaxlabs/synnax/pkg/api/certificate"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
)

var _ = Describe("Cursor", func() {
	apitestutil.ItChecksCursorName("certificate", func(name string) error {
		return apicertificate.RetrieveRequest{
			After: &apicertificate.Cursor{Name: &name},
		}.Validate()
	})
})
