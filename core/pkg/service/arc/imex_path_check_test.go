// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"crypto/rand"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a bare name that an older Arc file import keeps", func() {
	It("Should read the top-level channel of the bare name, when the channel of the "+
		"name in a folder whose path needs quotes has a higher key",
		func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			stand := MustSucceed(groupSvc.CreateOrRetrieve(
				ctx,
				"Stand "+rand.Text(),
				resource.TypeChannel,
			))
			top, nested := createNested(ctx, name, name, stand.Key)
			Expect(nested.Key()).To(BeNumerically(">", top.Key()))
			raw := "func f() f32 { return " + name + " }"
			key := importOlderArc(ctx, "arc", "paths", raw)
			var a arc.Arc
			Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
				To(Succeed())
			Expect(textOf(a.Base()).Materialize().Raw).To(Equal(raw))
			Expect(a.Base().Reads).To(BeEmpty())
			reads := programReadKeys(MustSucceed(svc.CompileProgram(ctx, key)))
			Expect(reads).To(ContainElement(top.Key()))
			Expect(reads).ToNot(ContainElement(nested.Key()))
		})
})
