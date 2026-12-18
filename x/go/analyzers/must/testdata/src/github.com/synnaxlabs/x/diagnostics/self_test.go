// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package diagnostics_test

import "github.com/synnaxlabs/x/diagnostics"

func Expect(any) Assertion { return Assertion{} }
func BeTrue() any          { return nil }

type Assertion struct{}

func (Assertion) To(any) {}

func ownCheck(d diagnostics.Diagnostics) {
	Expect(d.Empty()).To(BeTrue())
}
