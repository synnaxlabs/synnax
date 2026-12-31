// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"fmt"
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: description search", func() {
	uniqueWord := func() string { return fmt.Sprintf("kw%016x", rand.Uint64()) }
	find := func(ctx SpecContext, term string) channel.Keys {
		GinkgoHelper()
		var found []channel.Channel
		Expect(svc.NewRetrieve().Search(term).Entries(&found).Exec(ctx, db)).
			To(Succeed())
		return channel.KeysFromChannels(found)
	}

	It("Should keep a channel named by a word of the term when another channel's "+
		"description holds every word", func(ctx SpecContext) {
		first, second := uniqueWord(), uniqueWord()
		channels := []channel.Channel{
			{Handle: first, DataType: telem.Float32T, Virtual: true},
			{
				Handle:      UniqueChannelName(),
				DataType:    telem.Float32T,
				Virtual:     true,
				Description: second + " " + first,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &channels)
		})).To(Succeed())
		named := channel.Keys{channels[0].Key(), channels[1].Key()}
		Expect(find(ctx, first)).To(Equal(named))
		Expect(find(ctx, first+" "+second)).To(Equal(named))
	})
})
