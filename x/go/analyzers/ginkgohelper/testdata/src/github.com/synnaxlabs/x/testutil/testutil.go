// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil stubs the assertions of x/testutil that the analyzer checks.
package testutil

import "io"

func MustSucceed[T any](v T, _ error) T                 { return v }
func MustSucceedWithOffset[T any](int) func(T, error) T { return nil }
func MustOpen[T io.Closer](v T, _ error) T              { return v }
func DeferClose[T io.Closer](v T) T                     { return v }
