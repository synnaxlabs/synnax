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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv0 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	groupv0 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v0"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	rangerv0 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// storedPair is the shape that a v0.62 Core stored a range metadata pair in.
type storedPair struct {
	Range uuid.UUID `msgpack:"range"`
	Key   string    `msgpack:"key"`
	Value string    `msgpack:"value"`
}

func (p storedPair) GorpKey() string { return p.Range.String() + "<--->" + p.Key }

func (storedPair) CustomTypeName() string { return "KVPair" }

var _ = Describe("Range metadata upgrade", func() {
	It("Should keep the pairs and the keys of the signal channels", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		legacyDB := gorp.Wrap(n.DB.KV(), gorp.WithCodec(msgpack.Codec))
		renames := map[string]string{
			"sy_range_kv_set":        "sy_range_metadata_set",
			"sy_range_kv_delete":     "sy_range_metadata_delete",
			"sy_range_kv_action_set": "sy_range_metadata_action_set",
		}
		dataTypes := map[string]telem.DataType{
			"sy_range_kv_set":        telem.JSONT,
			"sy_range_kv_delete":     telem.StringT,
			"sy_range_kv_action_set": telem.JSONT,
		}
		root := groupv0.Group{Key: uuid.New(), Name: "Channels"}
		rootID := resource.ID{Type: resource.TypeGroup, Key: root.Key.String()}
		resources := append(
			make([]ontology.Resource, 0, 1+len(renames)),
			ontology.Resource{ID: rootID},
		)
		edges := append(
			make([]ontology.Relationship, 0, 1+len(renames)),
			parentOf(ontology.RootID, rootID),
		)
		keys := make(map[string]channel.Key, len(renames))
		for from, next := range renames {
			ch := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{{
				Name:     from,
				RawKey:   distchannel.FreeKey,
				DataType: dataTypes[from],
				Virtual:  true,
			}}))[0]
			keys[next] = ch.Key()
			Expect(gorp.WrapWriter[channelv0.Key, *channelv0.Channel](legacyDB).
				Set(ctx, &channelv0.Channel{
					Name:        ch.Name,
					Leaseholder: node.KeyFree,
					DataType:    ch.DataType,
					LocalKey:    ch.Key().LocalKey(),
					Virtual:     true,
				})).To(Succeed())
			id := resource.ID{Type: resource.TypeChannel, Key: ch.Key().String()}
			resources = append(resources, ontology.Resource{ID: id})
			edges = append(edges, parentOf(rootID, id))
		}
		rng := rangerv0.Range{
			Key:       uuid.New(),
			Name:      "Range",
			TimeRange: telem.SecondTS.SpanRange(telem.Second),
		}
		Expect(gorp.WrapWriter[rangerv0.Key, *rangerv0.Range](legacyDB).
			Set(ctx, &rng)).To(Succeed())
		pair := storedPair{Range: rng.Key, Key: "operator", Value: "ada"}
		Expect(gorp.WrapWriter[string, *storedPair](legacyDB).Set(ctx, &pair)).
			To(Succeed())
		Expect(gorp.WrapWriter[groupv0.Key, *groupv0.Group](legacyDB).
			Set(ctx, &root)).To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Resource](n.DB).
			Set(ctx, lo.ToSlicePtr(resources)...)).To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Relationship](n.DB).
			Set(ctx, lo.ToSlicePtr(edges)...)).To(Succeed())
		first := MustSucceed(svclayer.Open(ctx, n))
		Expect(first.Close(ctx)).To(Succeed())
		By("Opening again after the upgrade")
		l := MustOpenContext(svclayer.Open(ctx, n))
		var chs []channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchNames(append(lo.Keys(renames), lo.Values(renames)...)...)).
			Entries(&chs).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(lo.SliceToMap(chs, func(c channel.Channel) (string, channel.Key) {
			return c.Name, c.Key()
		})).To(Equal(keys))
		for _, c := range chs {
			Expect(l.Channel.IsBuiltin(c.Key())).To(BeTrue(), c.Name)
		}
		Expect(l.RangeMetadata.NewReader(n.DB).List(ctx, pair.Range)).To(Equal(
			[]metadata.Pair{{Range: pair.Range, Key: pair.Key, Value: pair.Value}},
		))
	})
})
