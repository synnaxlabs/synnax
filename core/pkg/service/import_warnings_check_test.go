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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Check: the warnings of an imported Arc of v0.62", func() {
	const (
		repeatedName = "Kept a channel name that several channels hold"
		dashedName   = "Read a name with a dash as a channel"
	)
	var n testutil.Node
	BeforeEach(func(ctx SpecContext) { n = testutil.NewNode(ctx) })
	// upgrade opens a Core of this version on a v0.62 store with the channels pt and
	// pt-01 and two time channels named clock. One times level at the top level. The
	// other one times pressure in the folder Stand A, and has the higher key when
	// folderLast is true.
	upgrade := func(
		ctx SpecContext, folderLast bool, cfgs ...service.LayerConfig,
	) *service.Layer {
		GinkgoHelper()
		stand := folder("Stand A")
		names := []string{"stamp_in", "pt", "pt-01", "out"}
		storeV062(ctx, n, names, func(cs []channelv1.Channel) {
			cs[0].DataType = telem.TimestampT
		}, stand)
		stored := make([]*channelv1.Channel, 0, 4)
		for i, inFolder := range []bool{!folderLast, folderLast} {
			clock := hostKeyV062(n, distchannel.LocalKey(2*i+1))
			value := hostKeyV062(n, distchannel.LocalKey(2*i+2))
			index := &channelv1.Channel{
				Name:        "clock",
				Leaseholder: clock.Lease(),
				LocalKey:    clock.LocalKey(),
				LocalIndex:  clock.LocalKey(),
				IsIndex:     true,
				DataType:    telem.TimestampT,
			}
			data := &channelv1.Channel{
				Name:        lo.Ternary(inFolder, "pressure", "level"),
				Leaseholder: value.Lease(),
				LocalKey:    value.LocalKey(),
				LocalIndex:  clock.LocalKey(),
				DataType:    telem.Float32T,
			}
			if inFolder {
				index.Group, data.Group = &stand.Key, &stand.Key
			}
			stored = append(stored, index, data)
		}
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, stored...)).To(Succeed())
		return MustOpenContext(layer.Open(ctx, n, cfgs...))
	}
	// importText imports a v0.62 file of an Arc of raw through the route, and returns
	// the text of the Arc. The importer may import an Arc and retrieve each channel and
	// folder. They may create a status when warned is true.
	importText := func(
		ctx SpecContext, l *service.Layer, name, raw string, warned bool,
	) string {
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
		creates := []resource.ID{{Type: resource.TypeArc}}
		if warned {
			creates = append(creates, resource.ID{Type: resource.TypeStatus})
		}
		id := importThroughRoute(
			ctx, n, l, env, `{"filename":"arc.json"}`,
			map[access.Action][]resource.ID{
				access.ActionCreate: creates,
				access.ActionRetrieve: {
					{Type: resource.TypeChannel}, {Type: resource.TypeGroup},
				},
				access.ActionUpdate: {{Type: resource.TypeArcDirectory}},
			},
		)
		return sourceOf(ctx, n, uuid.MustParse(id.Key))
	}
	// told returns the message of each status about the Arc with name.
	told := func(ctx SpecContext, l *service.Layer, name string) []string {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).
			To(Succeed())
		return lo.FilterMap(all, func(s status.Status[any], _ int) (string, bool) {
			return s.Message, s.Name == name
		})
	}

	DescribeTable("Should keep a name that two time channels had, and find one by path",
		func(ctx SpecContext, folderLast bool) {
			l := upgrade(ctx, folderLast)
			Expect(importText(ctx, l, "pump", "clock -> stamp_in", true)).
				To(Equal("clock -> stamp_in"))
			Expect(told(ctx, l, "pump")).To(HaveExactElements(repeatedName))
			Expect(importText(ctx, l, "valve", "'Stand A.clock' -> stamp_in", true)).
				To(Equal("import time\n\ntime.of('Stand A.pressure') -> stamp_in"))
		},
		Entry("with the higher key in the folder", true),
		Entry("with the higher key at the top level", false),
	)

	DescribeTable("Should import for a person with and without the right to warn",
		func(ctx SpecContext, raw, want, message string) {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			l := upgrade(ctx, true, service.LayerConfig{Instrumentation: ins})
			Expect(importText(ctx, l, "pump", raw, false)).To(Equal(want))
			Expect(told(ctx, l, "pump")).To(BeEmpty())
			Expect(logs.FilterMessage(message).All()).To(HaveExactElements(
				HaveField("ContextMap()", HaveKeyWithValue("name", "pump")),
			))
			Expect(importText(ctx, l, "valve", raw, true)).To(Equal(want))
			Expect(told(ctx, l, "valve")).To(HaveExactElements(message))
			Expect(logs.FilterMessage(message).Len()).To(Equal(1))
		},
		Entry("of a name that several channels hold",
			"clock -> stamp_in", "clock -> stamp_in", repeatedName),
		Entry("of a name with a dash",
			"pt-01 -> out", "'pt-01' -> out", dashedName),
	)
})
