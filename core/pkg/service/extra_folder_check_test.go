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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the channel for the marks of an imported Arc", func() {
	var (
		n testutil.Node
		l *service.Layer
		// pressures are the data channels of Stand A and of Stand B, and stands are the
		// keys of the two folders.
		pressures [2]channel.Key
		stands    [2]groupv1.Key
	)
	// Stand A and Stand B each hold a time channel clock and its data channel pressure.
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		folders := []groupv1.Group{folder("Stand A"), folder("Stand B")}
		storeV062(ctx, n, []string{"stamp_in"}, func(cs []channelv1.Channel) {
			cs[0].DataType = telem.TimestampT
		}, folders...)
		names := []string{"clock", "pressure", "clock", "pressure"}
		stored := lo.Map(names, func(name string, i int) *channelv1.Channel {
			isIndex := i%2 == 0
			key := hostKeyV062(n, distchannel.LocalKey(i+1))
			return &channelv1.Channel{
				Name:        name,
				Leaseholder: key.Lease(),
				LocalKey:    key.LocalKey(),
				LocalIndex:  distchannel.LocalKey(i/2*2 + 1),
				IsIndex:     isIndex,
				DataType:    lo.Ternary(isIndex, telem.TimestampT, telem.Float32T),
				Group:       &folders[i/2].Key,
			}
		})
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, stored...)).To(Succeed())
		pressures = [2]channel.Key{stored[1].Key(), stored[3].Key()}
		stands = [2]groupv1.Key{folders[0].Key, folders[1].Key}
		l = MustOpenContext(layer.Open(ctx, n))
	})
	// importText imports a v0.62 file of raw and returns the text of its Arc.
	importText := func(ctx context.Context, name, raw string) string {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(MustSucceed(json.Marshal(map[string]any{
			"version": 4,
			"type":    "arc-automation",
			"name":    name,
			"source": map[string]any{
				"mode": "text", "text": map[string]any{"raw": raw},
			},
		})), &env)).To(Succeed())
		var id resource.ID
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), nil)
			write, err := imp.Decode(env, name+".json")
			if err = errors.Combine(err, imp.Err()); err != nil {
				return err
			}
			id, err = write(ctx, tx, imex.ImportOptions{
				Allows: func(access.Action, resource.ID) bool { return true },
			})
			return err
		})).To(Succeed())
		return sourceOf(ctx, n, uuid.MustParse(id.Key))
	}

	It("Should not be the one of a time channel in another folder", func(
		ctx SpecContext,
	) {
		Expect(importText(ctx, "a", "stamp_in -> 'Stand A.clock'")).
			To(Equal("stamp_in -> 'Stand A.clock_extra'"))
		Expect(importText(ctx, "b", "stamp_in -> 'Stand B.clock'")).
			To(Equal("stamp_in -> 'Stand B.clock_extra'"))
	})

	It("Should not be the one of a time channel beside the data", func(
		ctx SpecContext,
	) {
		Expect(importText(ctx, "b", "stamp_in -> 'Stand B.clock'")).
			To(Equal("stamp_in -> 'Stand B.clock_extra'"))
		// The data of the time channel of Stand A moves to Stand B.
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := l.Channel.NewWriter(tx)
			if err := w.ChangeHandle(ctx, pressures[0], "flow", false); err != nil {
				return err
			}
			return w.SetGroup(ctx, &stands[1], pressures[0])
		})).To(Succeed())
		Expect(importText(ctx, "a", "stamp_in -> 'Stand A.clock'")).To(SatisfyAll(
			MatchRegexp(`^stamp_in -> 'Stand [AB]\.clock_extra(_\d+)?'$`),
			Not(Equal("stamp_in -> 'Stand B.clock_extra'")),
		))
	})

	It("Should not be a channel that a person made elsewhere", func(ctx SpecContext) {
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
				Handle: "clock_extra", DataType: telem.TimestampT, Virtual: true,
			})
		})).To(Succeed())
		Expect(importText(ctx, "a", "stamp_in -> 'Stand A.clock'")).
			To(Equal("stamp_in -> 'Stand A.clock_extra'"))
	})
})
