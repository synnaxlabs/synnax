// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package filter_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/filter"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Go Filter import conflicts", func() {
	DescribeTable(
		"Should fail when the service has the name of a package the request file uses",
		func(name string) {
			loader := NewMockFileLoader().Add(
				"schemas/x/filter", "@go output \"x/go/filter\"\n"+FilterSchema,
			)
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/`+name+`"

				Thing struct {
					key uuid { @key }
					@retrieve
				}
				Where filter Thing {
					key

					@go request_output "core/pkg/api/thing"
				}
			`, "thing", loader)
			Expect(filter.New(filter.DefaultOptions()).Generate(req)).Error().To(
				MatchError(And(
					ContainSubstring("filter thing.Where: import alias conflicts"),
					ContainSubstring("core/pkg/service/"+name),
				)),
			)
		},
		Entry("a package of the repo", "validate"),
		Entry("an external package", "msgpack"),
	)
})
