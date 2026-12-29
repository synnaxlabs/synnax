// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Names with spaces at an end of an older release", func() {
	It("Should number a label whose trimmed name is taken", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		c := color.Ref{Variant: color.FixedRef{Value: xcolor.Color{A: 255}}}
		Expect(gorp.WrapWriter[label.Key, *label.Label](n.DB).Set(
			ctx,
			&label.Label{Key: uuid.New(), Name: "Tank", Color: c},
			&label.Label{Key: uuid.New(), Name: "Tank ", Color: c},
		)).To(Succeed())
		forgetApplied(ctx, n.DB, "Label", "v63_trim_names")
		forgetApplied(ctx, n.DB, "Composition", "v63_number_duplicate_names")
		l := MustOpenContext(layer.Open(ctx, n))
		var stored []label.Label
		Expect(l.Label.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).To(Succeed())
		Expect(stored).To(ConsistOf(
			HaveField("Name", "Tank"),
			HaveField("Name", "Tank (1)"),
		))
	})
})
