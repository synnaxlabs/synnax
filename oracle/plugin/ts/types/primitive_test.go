// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/types"
)

var _ = DescribeTable("Primitive",
	func(name, expected string) { Expect(types.Primitive(name)).To(Equal(expected)) },
	Entry("text", "string", "string"),
	Entry("a UUID", "uuid", "string"),
	Entry("a boolean", "bool", "boolean"),
	Entry("an integer", "uint20", "number"),
	Entry("a float", "float64", "number"),
	Entry("a primitive with no plain type", "bytes", ""),
)
