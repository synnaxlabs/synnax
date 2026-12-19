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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the lists of an imported older Arc file", func() {
	It("Should list a channel in a folder that Arc cannot read when the text writes "+
		"it by a bare name", func(ctx SpecContext) {
		stand := MustSucceed(groupSvc.CreateOrRetrieve(
			ctx,
			"Stand "+rand.Text(),
			resource.TypeChannel,
		))
		src, dst := channeltestutil.UniqueChannelName(), channeltestutil.UniqueChannelName()
		_, nested := createNested(ctx, src, dst, stand.Key)
		raw := src + " -> " + dst
		key := importOlderArc(ctx, "arc", "lists", raw)
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		b := a.Base()
		Expect(textOf(b).Materialize().Raw).To(Equal(raw))
		Expect(b.Reads).To(BeEmpty())
		Expect(b.Writes).To(Equal([]channel.Key{nested.Key()}))
	})
})
