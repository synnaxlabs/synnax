// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/testutil"
)

type nameOrder struct {
	dir   gorp.Direction
	after string
}

func walkNames(_ SpecContext, o nameOrder) []string {
	names := []string{"Valve", "amber", "Breaker"}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	if o.dir == gorp.DirectionDesc {
		slices.Reverse(names)
	}
	if o.after == "" {
		return names
	}
	i := slices.Index(names, o.after)
	return names[i+1:]
}

var _ = Describe("DescribeNameOrder", func() {
	testutil.DescribeNameOrder(
		"names",
		func(dir gorp.Direction) nameOrder { return nameOrder{dir: dir} },
		func(dir gorp.Direction) nameOrder {
			return nameOrder{dir: dir, after: "Breaker"}
		},
		walkNames,
	)
})
