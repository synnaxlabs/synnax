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
	"context"
	"math/rand/v2"
	"strings"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Statuses of the upgrade of the index channels", func() {
	// told returns the statuses with name on the Core of n.
	told := func(
		ctx context.Context,
		n testutil.Node,
		l *service.Layer,
		name string,
	) (statuses []status.Status[any]) {
		GinkgoHelper()
		Expect(l.Status.NewRetrieve[any]().
			Where(status.MatchNames[any](name)).
			Entries(&statuses).
			Exec(ctx, n.DB)).To(Succeed())
		return statuses
	}

	DescribeTable("Should warn of an Arc whose text a person has to check", func(
		ctx SpecContext,
		raw, want, message, description string,
	) {
		n := testutil.NewNode(ctx)
		storeV062(
			ctx,
			n,
			[]string{"stamp_in", "cmd", "valve"},
			func(cs []channelv1.Channel) {
				cs[0].DataType = telem.TimestampT
				cs[1].DataType, cs[2].DataType = telem.Uint8T, telem.Uint8T
			},
		)
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "daq_time"}, {Name: "ai_0"},
		}))
		stored := lo.Map(keys, func(k distchannel.Channel, i int) *channelv1.Channel {
			return &channelv1.Channel{
				Name:        k.Name,
				Leaseholder: k.Leaseholder,
				LocalKey:    k.LocalKey,
				LocalIndex:  keys[0].LocalKey,
				IsIndex:     i == 0,
				DataType:    lo.Ternary(i == 0, telem.TimestampT, telem.Float32T),
			}
		})
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, stored...)).To(Succeed())
		key := storeArcV062(ctx, n, raw)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal(want))
		Expect(told(ctx, n, l, "text")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", message),
			HaveField("Description", description),
		)))
	},
		Entry("when a call changes the level that the time channel gave",
			"import control\n\nauthority (50 ai_0 200)\n1.0 -> ai_0\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=20, channel=valve)",
			"import control\n\nauthority (50 ai_0 50)\n1.0 -> ai_0\n"+
				"cmd -> control.set_authority(value=100, channel=ai_0)\n"+
				"cmd -> control.set_authority(value=20, channel=valve)",
			"Check a control authority",
			"The authority of `ai_0` on line 3 depended on its time channel, which "+
				"is gone. In v0.62, it was 50 until the first call of "+
				"`set_authority`. Set the authority that you want."),
		Entry("when its text does not parse",
			"daq_time -> -> stamp_in",
			"daq_time -> -> stamp_in",
			"Failed to read the text",
			"The upgrade could not read this program. If it uses a time channel, "+
				"replace it with `time.of` and a data channel, such as "+
				"`time.of(ai_0)`."),
	)

	It("Should name a time channel whose samples storage cannot read", func(
		ctx SpecContext,
	) {
		s := writeSourceStore(ctx, false, []telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS,
		})
		disk, kv := WrapFaultyFS(s.disk), s.kv.CrashClone(vfs.CrashCloneCfg{
			UnsyncedDataPercent: 100,
			RNG:                 rand.New(rand.NewPCG(1, 2)),
		})
		open := func() storagetestutil.Layer {
			GinkgoHelper()
			return storagetestutil.OpenLayer(
				GinkgoT().Context(), storage.LayerConfig{TSFS: disk, KVFS: kv},
			)
		}
		// The first open converts the store to the parts that the second one reads.
		Expect(open().Close()).To(Succeed())
		n := testutil.NewNode(
			ctx, distribution.LayerConfig{Storage: DeferClose(open()).Layer},
		)
		disk.SetOptions(WithFailWhere(FaultOpReadAt, func(name string) bool {
			return strings.HasSuffix(name, ".part")
		}))
		l := MustOpenContext(layer.Open(ctx, n))
		disk.SetOptions()
		Expect(told(ctx, n, l, "Time channels")).To(ContainElement(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Failed to check time channels for more times"),
			HaveField("Description", "Each channel now has timestamps of its own. "+
				"Storage could not read a part of the data, so the Core does not know "+
				"whether these time channels also held times at which none of their "+
				"channels has a sample: `time_0`. The samples of their channels keep "+
				"their times. The log of the Core names the file that failed."),
		)))
	})
})
