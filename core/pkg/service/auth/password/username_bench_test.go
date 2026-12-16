// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

import "testing"

// BenchmarkEnforceUsername measures the rule a create or rename applies.
func BenchmarkEnforceUsername(b *testing.B) {
	for b.Loop() {
		if _, err := enforceUsername("Alice-Operator"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFoldUsername measures the fold that a login without an exact match and each
// write of the folded index apply.
func BenchmarkFoldUsername(b *testing.B) {
	for b.Loop() {
		if foldUsername("Alice-Operator") == "" {
			b.Fatal("fold refused a valid username")
		}
	}
}
