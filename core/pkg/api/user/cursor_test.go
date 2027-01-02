// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user_test

import (
	. "github.com/onsi/ginkgo/v2"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apiuser "github.com/synnaxlabs/synnax/pkg/api/user"
)

var _ = Describe("Cursor", func() {
	apitestutil.ItChecksCursorName("user", func(name string) error {
		return apiuser.RetrieveRequest{After: &apiuser.Cursor{Name: &name}}.Validate()
	})
})
