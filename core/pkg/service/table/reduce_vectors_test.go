// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table_test

import (
	"encoding/json/v2"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	. "github.com/synnaxlabs/x/testutil"
)

// The vectors pin the reducer of the TypeScript client to the reducer of the Core.
const reduceVectorsPath = "../../../testdata/table_reduce/vectors.json"

type reduceCase struct {
	Name string `json:"name"`
	// Before holds the fields that differ from the start that the cases share.
	Before  map[string]any `json:"before"`
	Actions []table.Action `json:"actions"`
	// After holds the fields that the actions change.
	After map[string]any `json:"after"`
}

type reduceVectors struct {
	Before map[string]any `json:"before"`
	Cases  []reduceCase   `json:"cases"`
}

var _ = Describe("Reduce vectors", func() {
	var v reduceVectors
	Expect(json.Unmarshal(
		MustSucceed(os.ReadFile(reduceVectorsPath)),
		&v,
		json.RejectUnknownMembers(true),
	)).To(Succeed())
	decode := func(docs ...map[string]any) table.Table {
		GinkgoHelper()
		var t table.Table
		Expect(json.Unmarshal(
			MustSucceed(json.Marshal(lo.Assign(docs...))),
			&t,
			json.RejectUnknownMembers(true),
		)).To(Succeed())
		return t
	}
	DescribeTable(
		"Should",
		func(c reduceCase) {
			before := decode(v.Before, c.Before)
			Expect(MustSucceed(table.Reduce(before, c.Actions...))).
				To(Equal(decode(v.Before, c.Before, c.After)))
		},
		lo.Map(
			v.Cases,
			func(c reduceCase, _ int) TableEntry { return Entry(c.Name, c) },
		),
	)
})
