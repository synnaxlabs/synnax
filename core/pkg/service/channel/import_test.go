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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("ImportFactsOf", func() {
	var (
		db      *gorp.DB
		removed = distchannel.NewKey(1, 1)
		deleted = distchannel.NewKey(1, 4)
		data    = channel.Channel{
			Name: "ai_0", Leaseholder: 1, LocalKey: 2, DataType: telem.Float32T,
		}
		plain = channel.Channel{
			Name: "note", Leaseholder: 1, LocalKey: 3, DataType: telem.Float32T,
		}
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
			Set(ctx, &data, &plain)).To(Succeed())
		Expect(gorp.WrapWriter[channel.Key, *channel.RetiredClock](db).
			Set(ctx, &channel.RetiredClock{
				Key:   removed,
				Path:  "daq.daq_time",
				Users: channel.Keys{data.Key(), deleted},
			})).To(Succeed())
	})

	It("Should return the index that timed a channel until the upgrade", func(
		ctx SpecContext,
	) {
		Expect(channel.ImportFactsOf(ctx, db, channel.Keys{
			removed, data.Key(), plain.Key(),
		})).To(Equal(map[channel.Key]channel.IndexFact{
			removed: {
				Key: removed, Name: "daq.daq_time", Index: removed, IsIndex: true,
			},
			data.Key():  {Key: data.Key(), Name: "ai_0", Index: removed},
			plain.Key(): {Key: plain.Key(), Name: "note"},
		}))
	})
	It("Should leave out a deleted channel and an unknown one", func(ctx SpecContext) {
		Expect(channel.ImportFactsOf(ctx, db, channel.Keys{
			deleted, distchannel.NewKey(1, 99),
		})).To(BeEmpty())
	})
	It("Should return no fact for no keys", func(ctx SpecContext) {
		Expect(channel.ImportFactsOf(ctx, db, nil)).To(BeEmpty())
	})
})
