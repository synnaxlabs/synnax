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
	"fmt"
	"slices"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv0 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv0 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v0"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	rangerv0 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func parentOf(from, to resource.ID) ontology.Relationship {
	return ontology.Relationship{
		From: from,
		Type: ontology.RelationshipTypeParentOf,
		To:   to,
	}
}

func resources(ctx context.Context, db *gorp.DB) []ontology.Resource {
	GinkgoHelper()
	var out []ontology.Resource
	Expect(gorp.BindValues(gorp.NewRetrieve[string, *ontology.Resource](), &out).
		Exec(ctx, db)).To(Succeed())
	return out
}

func relationships(ctx context.Context, db *gorp.DB) []ontology.Relationship {
	GinkgoHelper()
	var out []ontology.Relationship
	Expect(gorp.BindValues(gorp.NewRetrieve[string, *ontology.Relationship](), &out).
		Exec(ctx, db)).To(Succeed())
	return out
}

var _ = Describe("Ontology drop", func() {
	It(
		"Should convert the edges of an upgraded store, then drop the ontology",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			legacyDB := gorp.Wrap(node.DB.KV(), gorp.WithCodec(msgpack.Codec))
			rootID := resource.ID{Type: resource.TypeBuiltin, Key: "root"}
			channels := groupv0.Group{Key: uuid.New(), Name: "Channels"}
			sensors := groupv0.Group{Key: uuid.New(), Name: "Sensors"}
			Expect(gorp.WrapWriter[groupv0.Key, *groupv0.Group](legacyDB).
				Set(ctx, &channels, &sensors)).To(Succeed())
			tr := telem.TimeRange{
				Start: telem.TimeStamp(5 * telem.Second),
				End:   telem.TimeStamp(10 * telem.Second),
			}
			parent := rangerv0.Range{Key: uuid.New(), Name: "Parent", TimeRange: tr}
			child := rangerv0.Range{Key: uuid.New(), Name: "Child", TimeRange: tr}
			Expect(gorp.WrapWriter[rangerv0.Key, *rangerv0.Range](legacyDB).
				Set(ctx, &parent, &child)).To(Succeed())
			channelsID := resource.ID{
				Type: resource.TypeGroup,
				Key:  channels.Key.String(),
			}
			sensorsID := resource.ID{
				Type: resource.TypeGroup,
				Key:  sensors.Key.String(),
			}
			Expect(gorp.WrapWriter[string, *ontology.Resource](legacyDB).Set(
				ctx,
				&ontology.Resource{ID: rootID},
				&ontology.Resource{ID: channelsID},
				&ontology.Resource{ID: sensorsID},
				&ontology.Resource{ID: parent.ResourceID()},
				&ontology.Resource{ID: child.ResourceID()},
			)).To(Succeed())
			Expect(gorp.WrapWriter[string, *ontology.Relationship](legacyDB).Set(
				ctx,
				new(parentOf(rootID, channelsID)),
				new(parentOf(channelsID, sensorsID)),
				new(parentOf(parent.ResourceID(), child.ResourceID())),
			)).To(Succeed())

			layer := MustOpenContext(svclayer.Open(ctx, node))

			By("Converting the group and range edges into fields")
			var g group.Group
			Expect(layer.Group.NewRetrieve().
				Where(group.MatchKeys(sensors.Key)).
				Entry(&g).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(g.Scope).To(Equal(resource.TypeChannel))
			Expect(g.Parent).To(BeNil())
			var r ranger.Range
			Expect(layer.Ranger.NewRetrieve().
				Where(ranger.MatchKeys(child.Key)).
				Entry(&r).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(r.Parent).To(HaveValue(Equal(parent.Key)))

			By("Deleting the built-in root group")
			Expect(layer.Group.NewRetrieve().
				Where(group.MatchKeys(channels.Key)).
				Exists(ctx, node.DB)).To(BeFalse())

			By("Deleting every resource and relationship")
			Expect(resources(ctx, node.DB)).To(BeEmpty())
			Expect(relationships(ctx, node.DB)).To(BeEmpty())
		},
	)

	It("Should log each label edge it drops", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		legacyDB := gorp.Wrap(node.DB.KV(), gorp.WithCodec(msgpack.Codec))
		labelID := resource.ID{Type: resource.TypeLabel, Key: uuid.New().String()}
		taskID := resource.ID{Type: resource.TypeTask, Key: uuid.New().String()}
		Expect(gorp.WrapWriter[string, *ontology.Relationship](legacyDB).Set(
			ctx,
			&ontology.Relationship{
				From: taskID,
				Type: ontology.RelationshipTypeLabeledBy,
				To:   labelID,
			},
		)).To(Succeed())
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		MustOpenContext(svclayer.Open(ctx, node, service.LayerConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		}))
		dropped := logs.FilterMessage(
			"dropped a label from a resource that cannot hold labels",
		).All()
		Expect(dropped).To(HaveLen(1))
		Expect(dropped[0].ContextMap()).To(Equal(map[string]any{
			"label":    labelID.String(),
			"resource": taskID.String(),
		}))
		Expect(relationships(ctx, node.DB)).To(BeEmpty())
	})

	It("Should not run again on a later open", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		Expect(MustSucceed(svclayer.Open(ctx, node)).Close(ctx)).To(Succeed())
		builtin := group.Group{Name: "Builtin", Scope: resource.TypeBuiltin}
		builtin.Key = uuid.New()
		rel := parentOf(
			resource.ID{Type: resource.TypeBuiltin, Key: "root"},
			builtin.ResourceID(),
		)
		Expect(gorp.WrapWriter[group.Key, *group.Group](node.DB).Set(ctx, &builtin)).
			To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Resource](node.DB).
			Set(ctx, &ontology.Resource{ID: builtin.ResourceID()})).To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Relationship](node.DB).Set(ctx, &rel)).
			To(Succeed())
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(layer.Group.NewRetrieve().
			Where(group.MatchKeys(builtin.Key)).
			Exists(ctx, node.DB)).To(BeTrue())
		Expect(resources(ctx, node.DB)).To(HaveLen(1))
		Expect(relationships(ctx, node.DB)).To(ConsistOf(rel))
	})
})

var _ = Describe("Retired channels", func() {
	names := []string{
		"sy_ontology_resource_set",
		"sy_ontology_resource_delete",
		"sy_ontology_relationship_set",
		"sy_ontology_relationship_delete",
		"sy_range_alias_set",
		"sy_range_alias_delete",
		"sy_range_alias_action_set",
		"sy_device_action_set",
		"sy_device_set",
		"sy_device_delete",
		"sy_calculation_status",
		"sy_calculation_state",
	}
	retrieve := func(
		ctx SpecContext,
		db *gorp.DB,
		l *service.Layer,
	) []channel.Channel {
		GinkgoHelper()
		var chs []channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchHandles(names...)).
			Entries(&chs).
			Exec(ctx, db)).To(Succeed())
		return chs
	}

	// create makes a channel of each retired name.
	create := func(ctx SpecContext, db *gorp.DB, l *service.Layer) []channel.Channel {
		GinkgoHelper()
		chs := make([]channel.Channel, len(names))
		for i, name := range names {
			chs[i] = channel.Channel{
				Handle:   name,
				DataType: telem.StringT,
				Virtual:  true,
				RawKey:   channel.FreeKey,
			}
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		Expect(retrieve(ctx, db, l)).To(HaveLen(len(names)))
		return chs
	}

	It(
		"Should delete the retired channels of an upgraded store",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			first := MustSucceed(svclayer.Open(ctx, n))
			create(ctx, n.DB, first)
			Expect(first.Close(ctx)).To(Succeed())
			second := MustSucceed(svclayer.Open(ctx, n))
			Expect(retrieve(ctx, n.DB, second)).To(BeEmpty())
			Expect(second.Close(ctx)).To(Succeed())
			By("Opening again with no channels to delete")
			Expect(retrieve(ctx, n.DB, MustOpenContext(svclayer.Open(ctx, n)))).
				To(BeEmpty())
		},
	)

	It("Should open and keep only the retired channel that a task reads into", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		first := MustSucceed(svclayer.Open(ctx, n))
		held := create(ctx, n.DB, first)[slices.Index(names, "sy_device_set")]
		dev := modbustestutil.NewServer(first.Rack.EmbeddedKey)
		tsk := modbustestutil.NewReadTask(dev.Key, held.Key())
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := first.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return first.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
		core, logs := observer.New(zapcore.WarnLevel)
		second := MustOpenContext(svclayer.Open(ctx, n, service.LayerConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(
				MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				})),
			)),
		}))
		Expect(retrieve(ctx, n.DB, second)).
			To(ConsistOf(HaveField("Handle", "sy_device_set")))
		kept := logs.FilterMessage(
			"kept a retired channel that another record references",
		).All()
		Expect(kept).To(HaveLen(1))
		Expect(kept[0].ContextMap()).To(SatisfyAll(
			HaveKeyWithValue("name", "sy_device_set"),
			HaveKeyWithValue("holder", ContainSubstring("modbus_read_config")),
		))
	})
})

// storedAlias is the shape that releases before v0.62 stored a range alias in.
type storedAlias struct {
	Range   uuid.UUID
	Channel uint32
	Alias   string
}

func (a storedAlias) GorpKey() string {
	return a.Range.String() + "---" + strconv.Itoa(int(a.Channel))
}

func (storedAlias) CustomTypeName() string { return "Alias" }

var _ = Describe("Range alias drop", func() {
	It("Should delete the range aliases of an upgraded store", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		legacyDB := gorp.Wrap(n.DB.KV(), gorp.WithCodec(msgpack.Codec))
		Expect(gorp.WrapWriter[string, *storedAlias](legacyDB).Set(
			ctx,
			&storedAlias{Range: uuid.New(), Channel: 1, Alias: "pressure"},
			&storedAlias{Range: uuid.New(), Channel: 2, Alias: "temperature"},
		)).To(Succeed())
		MustOpenContext(svclayer.Open(ctx, n))
		var aliases []storedAlias
		Expect(gorp.BindValues(gorp.NewRetrieve[string, *storedAlias](), &aliases).
			Exec(ctx, legacyDB)).To(Succeed())
		Expect(aliases).To(BeEmpty())
	})

	It("Should log each range alias it deletes", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		legacyDB := gorp.Wrap(n.DB.KV(), gorp.WithCodec(msgpack.Codec))
		alias := storedAlias{Range: uuid.New(), Channel: 1, Alias: "pressure"}
		Expect(gorp.WrapWriter[string, *storedAlias](legacyDB).Set(ctx, &alias)).
			To(Succeed())
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		MustOpenContext(svclayer.Open(ctx, n, service.LayerConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		}))
		deleted := logs.FilterMessage("deleted an entry").All()
		Expect(deleted).To(HaveLen(1))
		Expect(deleted[0].ContextMap()).To(Equal(map[string]any{
			"type": "Alias",
			"key":  alias.Range.String() + "---1",
		}))
	})
})

var _ = Describe("Metrics upgrade", func() {
	It("Should keep each metric in the Metrics group", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		legacyDB := gorp.Wrap(n.DB.KV(), gorp.WithCodec(msgpack.Codec))
		prefix := fmt.Sprintf("sy_node_%s_metrics_", n.Identity.HostKey)
		idx := distchannel.Channel{
			RawKey:   hostKeyV062(n, 1),
			Name:     prefix + "time",
			DataType: telem.TimestampT,
		}
		dataNames := []string{
			"cpu_percentage", "mem_percentage", "ts_size_gb", "kv_size_gb",
		}
		data := make([]distchannel.Channel, len(dataNames))
		for i, name := range dataNames {
			data[i] = distchannel.Channel{
				RawKey:   hostKeyV062(n, distchannel.LocalKey(i+2)),
				Name:     prefix + name,
				DataType: telem.Float32T,
			}
		}
		stored := append([]distchannel.Channel{idx}, data...)
		calcIdx := MustSucceed(n.CreateChannels(ctx, []distchannel.Channel{{
			Name:     prefix + "total_size_gb_time",
			RawKey:   distchannel.FreeKey,
			DataType: telem.TimestampT,
			Virtual:  true,
		}}))[0]
		calc := MustSucceed(n.CreateChannels(ctx, []distchannel.Channel{{
			Name:     prefix + "total_size_gb",
			RawKey:   distchannel.FreeKey,
			DataType: telem.Float32T,
			Virtual:  true,
		}}))[0]
		var (
			root      = groupv0.Group{Key: uuid.New(), Name: "Channels"}
			metrics   = groupv0.Group{Key: uuid.New(), Name: "Metrics"}
			rootID    = resource.ID{Type: resource.TypeGroup, Key: root.Key.String()}
			metricsID = resource.ID{Type: resource.TypeGroup, Key: metrics.Key.String()}
			resources = append(
				make([]ontology.Resource, 0, 4+len(stored)),
				ontology.Resource{ID: rootID},
				ontology.Resource{ID: metricsID},
			)
			edges = []ontology.Relationship{
				parentOf(ontology.RootID, rootID),
				parentOf(rootID, metricsID),
			}
			records = make([]channelv0.Channel, 0, len(stored)+2)
		)
		for _, ch := range append(stored, calcIdx, calc) {
			rec := channelv0.Channel{
				Name:        ch.Name,
				Leaseholder: ch.Key().Lease(),
				DataType:    ch.DataType,
				IsIndex:     ch.Key() == idx.Key() || ch.Key() == calcIdx.Key(),
				LocalKey:    ch.Key().LocalKey(),
				LocalIndex:  idx.Key().LocalKey(),
				Virtual:     ch.Virtual,
			}
			if ch.Virtual {
				rec.LocalIndex = calcIdx.Key().LocalKey()
			}
			if ch.Name == calc.Name {
				rec.Expression = fmt.Sprintf(
					"return %sts_size_gb + %skv_size_gb", prefix, prefix,
				)
			}
			records = append(records, rec)
			id := resource.ID{Type: resource.TypeChannel, Key: ch.Key().String()}
			resources = append(resources, ontology.Resource{ID: id})
			// 0.60 gave the index of a calculated metric no group edge.
			if ch.Name != calcIdx.Name {
				edges = append(edges, parentOf(metricsID, id))
			}
		}
		Expect(gorp.WrapWriter[channelv0.Key, *channelv0.Channel](legacyDB).
			Set(ctx, lo.ToSlicePtr(records)...)).To(Succeed())
		Expect(gorp.WrapWriter[groupv0.Key, *groupv0.Group](legacyDB).
			Set(ctx, &root, &metrics)).To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Resource](n.DB).
			Set(ctx, lo.ToSlicePtr(resources)...)).To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Relationship](n.DB).
			Set(ctx, lo.ToSlicePtr(edges)...)).To(Succeed())
		layer := MustOpenContext(svclayer.Open(ctx, n))
		var chs []channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchHandles(lo.Map(
				records,
				func(r channelv0.Channel, _ int) string { return r.Name },
			)...)).
			Entries(&chs).
			Exec(ctx, n.DB)).To(Succeed())
		names := append(
			lo.Map(
				stored[1:],
				func(ch distchannel.Channel, _ int) string { return ch.Name },
			),
			calc.Name,
		)
		Expect(
			lo.Map(chs, func(ch channel.Channel, _ int) string { return ch.Handle }),
		).
			To(ConsistOf(names))
		for _, ch := range chs {
			Expect(ch.Group).To(HaveValue(Equal(metrics.Key)), ch.Handle)
		}
	})
})

var _ = Describe("Group drop report", func() {
	It("Should report each channel that the upgrade removed from a group",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			legacyDB := gorp.Wrap(n.DB.KV(), gorp.WithCodec(msgpack.Codec))
			chs := MustSucceed(n.CreateChannels(ctx, []distchannel.Channel{
				{
					Name:     "oil_temp",
					RawKey:   distchannel.FreeKey,
					DataType: telem.Float32T,
					Virtual:  true,
				},
				{
					Name:     "water_temp",
					RawKey:   distchannel.FreeKey,
					DataType: telem.Float32T,
					Virtual:  true,
				},
				{
					Name:     "flow_rate",
					RawKey:   distchannel.FreeKey,
					DataType: telem.Float32T,
					Virtual:  true,
				},
			}))
			var (
				channels = groupv0.Group{Key: uuid.New(), Name: "Channels"}
				devices  = groupv0.Group{Key: uuid.New(), Name: "Devices"}
				// Cryomech is first by key and by bytes, so only a pick by name that
				// ignores case keeps alpha.
				cryomech = groupv0.Group{
					Key:  uuid.MustParse("00000000-0000-4000-8000-000000000001"),
					Name: "Cryomech",
				}
				alpha = groupv0.Group{
					Key:  uuid.MustParse("ffffffff-ffff-4fff-bfff-ffffffffffff"),
					Name: "alpha",
				}
				compressors = groupv0.Group{Key: uuid.New(), Name: "Compressors"}
				// Mixed has no parent and holds two kinds of members, so the upgrade
				// deletes it.
				mixed = groupv0.Group{Key: uuid.New(), Name: "Mixed"}
				id    = func(g groupv0.Group) resource.ID {
					return resource.ID{Type: resource.TypeGroup, Key: g.Key.String()}
				}
				oil = resource.ID{
					Type: resource.TypeChannel,
					Key:  chs[0].Key().String(),
				}
				water = resource.ID{
					Type: resource.TypeChannel,
					Key:  chs[1].Key().String(),
				}
				flow = resource.ID{
					Type: resource.TypeChannel,
					Key:  chs[2].Key().String(),
				}
				groups = []groupv0.Group{
					channels,
					devices,
					cryomech,
					alpha,
					compressors,
					mixed,
				}
				res = append(
					make([]ontology.Resource, 0, 3+len(groups)),
					ontology.Resource{ID: oil},
					ontology.Resource{ID: water},
					ontology.Resource{ID: flow},
				)
				recs = make([]channelv0.Channel, 0, len(chs))
			)
			for _, ch := range chs {
				recs = append(recs, channelv0.Channel{
					Name:        ch.Name,
					Leaseholder: ch.Key().Lease(),
					DataType:    ch.DataType,
					LocalKey:    ch.Key().LocalKey(),
					Virtual:     ch.Virtual,
				})
			}
			for _, g := range groups {
				res = append(res, ontology.Resource{ID: id(g)})
			}
			Expect(gorp.WrapWriter[channelv0.Key, *channelv0.Channel](legacyDB).
				Set(ctx, lo.ToSlicePtr(recs)...)).To(Succeed())
			Expect(gorp.WrapWriter[groupv0.Key, *groupv0.Group](legacyDB).
				Set(ctx, lo.ToSlicePtr(groups)...)).To(Succeed())
			Expect(gorp.WrapWriter[string, *ontology.Resource](n.DB).
				Set(ctx, lo.ToSlicePtr(res)...)).To(Succeed())
			Expect(gorp.WrapWriter[string, *ontology.Relationship](n.DB).Set(
				ctx,
				new(parentOf(ontology.RootID, id(channels))),
				new(parentOf(ontology.RootID, id(devices))),
				new(parentOf(id(channels), id(cryomech))),
				new(parentOf(id(channels), id(alpha))),
				new(parentOf(id(devices), id(compressors))),
				new(parentOf(id(cryomech), oil)),
				new(parentOf(id(alpha), oil)),
				new(parentOf(id(compressors), water)),
				new(parentOf(id(compressors), resource.ID{
					Type: resource.TypeChannel,
					Key:  "999999",
				})),
				new(parentOf(id(mixed), flow)),
				new(parentOf(id(mixed), resource.ID{
					Type: resource.TypeSchematic,
					Key:  uuid.New().String(),
				})),
			)).To(Succeed())
			layer := MustOpenContext(svclayer.Open(ctx, n))

			By("Keeping a channel of several groups in the first group by name")
			var migrated []channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchHandles("oil_temp", "water_temp")).
				Entries(&migrated).
				Exec(ctx, n.DB)).To(Succeed())
			groupOf := make(map[string]*group.Key, len(migrated))
			for _, ch := range migrated {
				groupOf[ch.Handle] = ch.Group
			}
			Expect(groupOf["oil_temp"]).To(HaveValue(Equal(alpha.Key)))
			Expect(groupOf["water_temp"]).To(BeNil())

			By("Writing a warning status for each removal")
			var statuses []status.Status[any]
			Expect(layer.Status.NewRetrieve[any]().
				Entries(&statuses).
				Exec(ctx, n.DB)).To(Succeed())
			type report struct{ name, message, description string }
			var reports []report
			for _, s := range statuses {
				if s.Message == "Removed channel from group" {
					Expect(s.Variant).To(Equal(status.VariantWarning))
					reports = append(reports, report{s.Name, s.Message, s.Description})
				}
			}
			Expect(reports).To(ConsistOf(
				report{
					name:    "Cryomech",
					message: "Removed channel from group",
					description: `A channel can now be in only one group, so the ` +
						`upgrade removed channel "oil_temp" from group "Cryomech". It ` +
						`kept the channel in the group that comes first by name.`,
				},
				report{
					name:    "Compressors",
					message: "Removed channel from group",
					description: `The upgrade removed channel "water_temp" from group ` +
						`"Compressors", because that group cannot hold a channel.`,
				},
				report{
					name:    "Compressors",
					message: "Removed channel from group",
					description: `The upgrade removed channel "999999" from group ` +
						`"Compressors", because that group cannot hold a channel.`,
				},
				report{
					name:    "Mixed",
					message: "Removed channel from group",
					description: `The upgrade deleted group "Mixed", so channel ` +
						`"flow_rate" is no longer in it.`,
				},
			))
		},
	)
})
