// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"bytes"
	"slices"
)

// OrderNames returns the four names that CreateNameOrder creates, each with prefix.
func OrderNames(prefix string) []string {
	return []string{
		prefix + "beta",
		prefix + "Alpha",
		prefix + "Gamma",
		prefix + "alpha",
	}
}

// CreateNameOrder calls create with each of OrderNames(prefix) and returns the keys in
// the order a retrieve sorts them by name. The order ignores case, and Gorp orders the
// two equal names by the trailing bytes of the key.
func CreateNameOrder[K ~[16]byte](prefix string, create func(name string) K) []K {
	names := OrderNames(prefix)
	beta := create(names[0])
	upper := create(names[1])
	gamma := create(names[2])
	lower := create(names[3])
	tie := []K{upper, lower}
	slices.SortFunc(tie, func(a, b K) int {
		slices.Reverse(a[:])
		slices.Reverse(b[:])
		return bytes.Compare(a[:], b[:])
	})
	return []K{tie[0], tie[1], beta, gamma}
}
