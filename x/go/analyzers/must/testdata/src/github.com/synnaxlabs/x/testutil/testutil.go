// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

func MustSucceed[T any](value T, err error) T           { return value }
func MustSucceed2[A, B any](a A, b B, err error) (A, B) { return a, b }
func MustBeOK[T any](value T, ok bool) T                { return value }
