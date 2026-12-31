// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("MatchWhere", func() {
	DescribeTable("Should reject a line that sets no operator",
		func(w server.Where, path string) {
			Expect(server.MatchWhere(w)).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(filter.ErrNoOperator),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("the key", server.Where{Key: &filter.Set[server.Key]{}}, "key"),
		Entry("the name", server.Where{Name: &filter.String{}}, "name"),
		Entry("the rack", server.Where{Rack: &filter.Set[rack.Key]{}}, "rack"),
	)

	It("Should return a path error for an invalid name regex", func() {
		regex := "(a"
		Expect(server.MatchWhere(server.Where{
			Or: []server.Where{{Name: &filter.String{Regex: &regex}}},
		})).Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(ContainSubstring("or.0.name.regex")),
		))
	})
})
