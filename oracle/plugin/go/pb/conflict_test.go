// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/pb"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Go PB import conflicts", func() {
	It("Should fail when the Go package has the name of a package it uses", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/types"
			@pb

			Node struct {
				key uint12
			}
		`, "types", NewMockFileLoader())
		Expect(pb.New(pb.DefaultOptions()).Generate(req)).Error().To(MatchError(And(
			ContainSubstring("import alias conflicts"),
			ContainSubstring("github.com/synnaxlabs/x/types"),
		)))
	})
})
