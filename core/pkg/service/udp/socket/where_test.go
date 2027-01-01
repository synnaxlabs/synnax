// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("MatchWhere", func() {
	DescribeTable("Should reject a line that sets no operator",
		func(w socket.Where, path string) {
			Expect(socket.MatchWhere(w)).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(filter.ErrNoOperator),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("the key", socket.Where{Key: &filter.Set[socket.Key]{}}, "key"),
		Entry("the name", socket.Where{Name: &filter.String{}}, "name"),
		Entry("the rack", socket.Where{Rack: &filter.Set[rack.Key]{}}, "rack"),
	)

	It("Should return a path error for an invalid name regex", func() {
		regex := "(a"
		Expect(socket.MatchWhere(socket.Where{
			Or: []socket.Where{{Name: &filter.String{Regex: &regex}}},
		})).Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(ContainSubstring("or.0.name.regex")),
		))
	})
})
