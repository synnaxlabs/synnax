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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/x/curve"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Testutil", func() {
	It("Should create a scale and set one of its fields", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		scales := MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		key := MustSucceed(testutil.Create(ctx, db, scales, "V"))
		Expect(testutil.Set(ctx, db, scales, key, 250, "curve", "slope")).To(Succeed())
		var s scale.Scale
		Expect(scales.NewRetrieve().
			Where(scale.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		Expect(s.InputUnit).To(Equal("V"))
		Expect(s.Curve.Variant).To(Equal(curve.LinearCurve{Slope: 250}))
	})
})
