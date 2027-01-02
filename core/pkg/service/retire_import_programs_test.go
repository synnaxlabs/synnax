// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
)

// fullTx is a transaction in which each write of a channel fails with err.
type fullTx struct {
	gorp.Tx
	err error
}

func (t fullTx) Set(ctx context.Context, key, value []byte) error {
	if bytes.Contains(key, []byte("Channel")) {
		return t.err
	}
	return t.Tx.Set(ctx, key, value)
}

var errRead = errors.New("disk is gone")

// unreadableTx fails each read after the first left reads.
type unreadableTx struct {
	gorp.Tx
	left int
}

func (t *unreadableTx) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if t.left--; t.left < 0 {
		return nil, nil, errRead
	}
	return t.Tx.Get(key, opts...)
}

func (t *unreadableTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if t.left--; t.left < 0 {
		return nil, errRead
	}
	return t.Tx.OpenIterator(opts)
}

var _ = Describe("Import of an Arc of v0.62 after the upgrade", func() {
	const (
		// before is the version of an Arc file of v0.62, and after the one of v0.63.
		before = 4
		after  = 5
	)
	var (
		n testutil.Node
		// daqTime timed ai0 and ai1.
		daqTime, ai0, ai1 channelv1.Channel
		// doubledTime is the time channel that v0.62 gave the calculation doubled.
		doubledTime channelv1.Channel
		// stampIn holds times.
		stampIn channelv1.Channel
		// allows are the rights of the importer.
		allows func(access.Action, resource.ID) bool
		// files counts the files of a spec.
		files int
	)
	// write stores a sample of each of channels at each of stamps on daqTime.
	write := func(ctx SpecContext, stamps telem.Series, channels ...channelv1.Channel) {
		GinkgoHelper()
		clock := uint32(daqTime.Key())
		keys := make([]cesium.ChannelKey, 1, len(channels)+1)
		keys[0] = clock
		series := make([]telem.Series, 1, len(channels)+1)
		series[0] = stamps
		dataTypes := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
		for _, ch := range channels {
			key := uint32(ch.Key())
			keys, dataTypes[key] = append(keys, key), telem.Float32T
			series = append(
				series, telem.MakeSeries(telem.Float32T, int(stamps.Len())),
			)
		}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    dataTypes,
			Clock:    clock,
			Start:    stamps.ValueAt[telem.TimeStamp](0),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		allows = func(access.Action, resource.ID) bool { return true }
		files = 0
		n = testutil.NewNode(ctx)
		channels := []string{"trig", "stamp_in", "doubled_time", "doubled"}
		others := storeV062(ctx, n, channels, func(cs []channelv1.Channel) {
			cs[1].DataType = telem.TimestampT
			cs[2].DataType, cs[2].IsIndex = telem.TimestampT, true
			cs[2].LocalIndex, cs[3].LocalIndex = cs[2].LocalKey, cs[2].LocalKey
			cs[3].Expression = "return trig * 2"
		})
		stampIn, doubledTime = others[1], others[2]
		names := []string{"daq_time", "ai_0", "ai_1"}
		stored := lo.Map(names, func(name string, i int) channelv1.Channel {
			key := hostKeyV062(n, distchannel.LocalKey(i+1))
			return channelv1.Channel{
				Name:        name,
				Leaseholder: key.Lease(),
				LocalKey:    key.LocalKey(),
				LocalIndex:  1,
				DataType:    telem.Float32T,
			}
		})
		stored[0].DataType, stored[0].IsIndex = telem.TimestampT, true
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
		daqTime, ai0, ai1 = stored[0], stored[1], stored[2]
	})
	// upgrade opens a Core of this version on the store, in which ai_1 has the newest
	// sample.
	upgrade := func(ctx SpecContext, cfgs ...service.LayerConfig) *service.Layer {
		GinkgoHelper()
		write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3), ai0, ai1)
		write(ctx, telem.NewSeriesSecondsTSV(4), ai1)
		return MustOpenContext(layer.Open(ctx, n, cfgs...))
	}
	// putInFolder moves ai_0 and ai_1 to the folder stand.
	putInFolder := func(
		ctx context.Context, l *service.Layer, keys ...channel.Key,
	) {
		GinkgoHelper()
		folder := group.Group{Name: "stand", Scope: resource.TypeChannel}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Group.NewWriter(tx).Create(ctx, &folder); err != nil {
				return err
			}
			return l.Channel.NewWriter(tx).
				SetGroup(ctx, &folder.Key, keys...)
		})).To(Succeed())
	}

	// calculateTime creates a calculated channel daq_time of the times of ai_0.
	calculateTime := func(ctx context.Context, l *service.Layer) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Calculation.NewWriter(tx).CreateTimeOf(
				ctx, ai0.Key(), channel.Channel{Name: "daq_time"},
			)
			return err
		})).To(Succeed())
	}

	// fileOf returns a file of version with an Arc of source. The first file of a spec
	// names it pump, the second pump_2, and so on.
	fileOf := func(version int, source any) (env imex.Envelope) {
		GinkgoHelper()
		files++
		name := "pump"
		if files > 1 {
			name += "_" + strconv.Itoa(files)
		}
		Expect(json.Unmarshal(MustSucceed(json.Marshal(map[string]any{
			"version": version,
			"type":    "arc-automation",
			"name":    name,
			"source":  source,
		})), &env)).To(Succeed())
		return env
	}
	textOf := func(raw string) map[string]any {
		return map[string]any{"mode": "text", "text": map[string]any{"raw": raw}}
	}
	// importInto imports env into parent.
	importInto := func(
		ctx context.Context,
		l *service.Layer,
		parent resource.ID,
		env imex.Envelope,
	) (id resource.ID) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), nil)
			write, err := imp.Decode(env, "pump.json")
			if err = errors.Combine(err, imp.Err()); err != nil {
				return err
			}
			id, err = write(ctx, tx, imex.ImportOptions{Parent: parent, Allows: allows})
			return err
		})).To(Succeed())
		return id
	}
	// importSource imports a file of version with an Arc of source.
	importSource := func(
		ctx context.Context,
		l *service.Layer,
		version int,
		source any,
	) svcarc.Key {
		GinkgoHelper()
		id := importInto(ctx, l, resource.ID{}, fileOf(version, source))
		return uuid.MustParse(id.Key)
	}
	importText := func(
		ctx context.Context,
		l *service.Layer,
		version int,
		raw string,
	) string {
		GinkgoHelper()
		return sourceOf(ctx, n, importSource(ctx, l, version, textOf(raw)))
	}
	importGraph := func(
		ctx context.Context,
		l *service.Layer,
		g graph.Graph,
	) svcarc.Key {
		GinkgoHelper()
		return importSource(
			ctx, l, before, arcv4.Source{Variant: arcv4.GraphSource{Graph: g}},
		)
	}
	graphOf := func(ctx context.Context, key svcarc.Key) graph.Graph {
		GinkgoHelper()
		var a svcarc.Arc
		Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
			Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
			Exec(ctx, n.DB)).To(Succeed())
		src, ok := a.Base().Source.Variant.(svcarc.GraphSource)
		Expect(ok).To(BeTrue())
		return src.Graph
	}
	// programOf returns the text of the Arc with key, or its graph. An import stores no
	// functions as an empty list, the upgrade as none.
	programOf := func(ctx context.Context, key svcarc.Key) any {
		GinkgoHelper()
		var a svcarc.Arc
		Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
			Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
			Exec(ctx, n.DB)).To(Succeed())
		if src, ok := a.Base().Source.Variant.(svcarc.TextSource); ok {
			return src.Text.Materialize().Raw
		}
		g := graphOf(ctx, key)
		if len(g.Functions) == 0 {
			g.Functions = nil
		}
		return g
	}
	arcCount := func(ctx context.Context) int {
		GinkgoHelper()
		return MustSucceed(
			gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().Count(ctx, n.DB),
		)
	}
	// report is what a status tells a person.
	type report struct {
		Variant              status.Variant
		Message, Description string
	}
	// told reads every status, since a write through fullTx is in no index. It sorts
	// them, since their keys are random.
	told := func(ctx context.Context, l *service.Layer, name string) []report {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).
			To(Succeed())
		reports := lo.FilterMap(all, func(s status.Status[any], _ int) (report, bool) {
			return report{s.Variant, s.Message, s.Description}, s.Name == name
		})
		slices.SortFunc(reports, func(a, b report) int {
			return cmp.Or(
				cmp.Compare(a.Message, b.Message),
				cmp.Compare(a.Description, b.Description),
			)
		})
		return reports
	}
	names := func(ctx context.Context, l *service.Layer) []string {
		GinkgoHelper()
		var channels []channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchBuiltin(false)).
			Entries(&channels).
			Exec(ctx, n.DB)).To(Succeed())
		return lo.Map(channels, func(c channel.Channel, _ int) string { return c.Name })
	}

	// The name of storeArcV062 is text.
	DescribeTable("Should make of a text what the upgrade made of the stored one", func(
		ctx SpecContext,
		raw string,
		changes bool,
	) {
		stored := storeArcV062(ctx, n, raw)
		l := upgrade(ctx)
		upgraded := sourceOf(ctx, n, stored)
		if changes {
			Expect(upgraded).ToNot(Equal(raw))
		} else {
			Expect(upgraded).To(Equal(raw))
		}
		channels := names(ctx, l)
		Expect(importText(ctx, l, before, raw)).To(Equal(upgraded))
		Expect(told(ctx, l, "pump")).To(Equal(told(ctx, l, "text")))
		Expect(names(ctx, l)).To(ConsistOf(channels))
	},
		Entry("that reads the time channel", "daq_time -> stamp_in", true),
		Entry("that reads it beside its data",
			"func log() {\n\tstamp_in = daq_time\n}\nai_0 -> log()", true),
		Entry("with a function that takes it",
			"func log(c chan i64 ns) {\n\tstamp_in = c\n}\ntrig -> log(c=daq_time)",
			true),
		Entry("with a function that it and its data start",
			"func log() {\n\ttrig = ai_0\n}\ndaq_time -> log()\nai_0 -> log()", true),
		Entry("that writes marks", "stamp_in -> daq_time", true),
		Entry("that writes it beside its data",
			"func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\ntrig -> log()",
			false),
		Entry("with a level for it", "authority (daq_time 50)\n1.0 -> ai_0", true),
		Entry("with a level for it and one for all",
			"authority (200 daq_time 50)\n1.0 -> ai_0", true),
		Entry("with a level for the data alone",
			"authority (50 ai_0 200)\n1.0 -> ai_0", true),
		Entry("with a call for the data alone",
			"import control\n\nauthority 50\n1.0 -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=100)\n"+
				"u8(trig) -> control.set_authority(value=150, channel=ai_0)", true),
		Entry("with levels that cross",
			"import control\n\ntrig -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=100, channel=daq_time)\n"+
				"u8(stamp_in > 0) -> control.set_authority(value=50, channel=ai_0)",
			false),
		Entry("that does not parse", "daq_time -> -> stamp_in", false),
		Entry("with no time channel", "trig -> ai_0", false),
	)

	DescribeTable("Should move a time channel named struct as any other", func(
		ctx SpecContext,
		raw, want string,
	) {
		daqTime.Name = "struct"
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, &daqTime)).To(Succeed())
		stored := storeArcV062(ctx, n, raw)
		l := upgrade(ctx)
		Expect(sourceOf(ctx, n, stored)).To(Equal(want))
		Expect(importText(ctx, l, before, raw)).To(Equal(want))
		Expect(told(ctx, l, "pump")).To(Equal(told(ctx, l, "text")))
	},
		Entry("in a read", "struct -> stamp_in",
			"import time\n\ntime.of(ai_1) -> stamp_in"),
		Entry("in a read beside a local of the name",
			"func log(struct f32) {\n    stamp_in = 0\n}\n"+
				"trig -> log()\nstruct -> stamp_in",
			"import time\n\nfunc log(struct_1 f32) {\n    stamp_in = 0\n}\n"+
				"trig -> log()\ntime.of(ai_1) -> stamp_in"),
	)

	Describe("a graph", func() {
		node := func(function string, ch channelv1.Channel) msgpack.EncodedJSON {
			return msgpack.EncodedJSON{"type": function, "channel": float64(ch.Key())}
		}
		// connect returns a graph with a node from that triggers a node to.
		connect := func(from, to msgpack.EncodedJSON) graph.Graph {
			param := ir.DefaultInputParam
			if to["type"] == "set_authority" {
				param = ir.DefaultOutputParam
			}
			return graph.Graph{
				Nodes:  graph.Nodes{{Key: "from"}, {Key: "to"}},
				Inputs: map[string]msgpack.EncodedJSON{"from": from, "to": to},
				Edges: graph.Edges{{
					Key:    "e",
					Source: ir.Handle{Node: "from", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "to", Param: param},
				}},
			}
		}

		// A graph that becomes the text raw has an empty kept. Another one stays, for
		// the reason kept.
		DescribeTable("Should make of it what the upgrade made of the stored one", func(
			ctx SpecContext,
			build func() graph.Graph,
			raw, kept string,
		) {
			// The step takes the keys that n issued after its first open for unissued.
			markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
			g := build()
			stored := storeNamedArcV062(
				ctx, n, "text", arcv4.Source{Variant: arcv4.GraphSource{Graph: g}},
			)
			l := upgrade(ctx)
			upgraded := programOf(ctx, stored)
			if kept == "" {
				Expect(upgraded).To(ContainSubstring(raw))
			} else {
				Expect(upgraded).To(BeAssignableToTypeOf(graph.Graph{}))
				Expect(told(ctx, l, "text")).To(ContainElement(SatisfyAll(
					HaveField("Message", "Kept as a graph"),
					HaveField("Description", ContainSubstring(kept)),
				)))
			}
			Expect(programOf(ctx, importGraph(ctx, l, g))).To(Equal(upgraded))
			Expect(told(ctx, l, "pump")).To(Equal(told(ctx, l, "text")))
			// A second import of the file does the same.
			Expect(programOf(ctx, importGraph(ctx, l, g))).To(Equal(upgraded))
			Expect(told(ctx, l, "pump_2")).To(Equal(told(ctx, l, "text")))
		},
			Entry("that names no time channel", func() graph.Graph {
				return connect(node("on", ai0), node("write", ai1))
			}, "ai_0 -> ai_1", ""),
			Entry("with no text form", func() graph.Graph {
				g := connect(node("on", ai0), msgpack.EncodedJSON{"type": "ge"})
				g.Edges[0].Target.Param = ir.LHSInputParam
				g.Nodes = append(g.Nodes, graph.Node{Key: "bound"})
				g.Inputs["bound"] = node("on", ai1)
				g.Edges = append(g.Edges, graph.Edge{
					Key:    "bound",
					Source: ir.Handle{Node: "bound", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "to", Param: ir.RHSInputParam},
				})
				return g
			}, "", "edges feed 2 params of node to"),
			Entry("that does not compile", func() graph.Graph {
				return connect(node("on", daqTime), node("write", ai0))
			}, "", "i64 ns is not compatible with f32"),
			Entry("that reads the time channel", func() graph.Graph {
				return connect(node("on", daqTime), node("write", stampIn))
			}, "time.of(channel=ai_1) -> stamp_in", ""),
			Entry("that writes marks", func() graph.Graph {
				return connect(node("on", stampIn), node("write", daqTime))
			}, "stamp_in -> daq_time_extra", ""),
			Entry("with a level for the time channel", func() graph.Graph {
				to := node("set_authority", daqTime)
				to["value"] = 50.0
				g := connect(node("on", ai1), to)
				g.Nodes = append(g.Nodes, graph.Node{Key: "data"})
				g.Inputs["data"] = node("write", ai0)
				g.Edges = append(g.Edges, graph.Edge{
					Key:    "data",
					Source: ir.Handle{Node: "from", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "data", Param: ir.DefaultInputParam},
				})
				return g
			}, "", "does not compile"),
		)

		It("Should keep a graph of a channel that the Core does not have", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			none := channelv1.Channel{Leaseholder: ai0.Leaseholder, LocalKey: 999}
			g := graphOf(ctx, importGraph(
				ctx, l, connect(node("on", ai0), node("write", none)),
			))
			Expect(g.Inputs["from"]["channel"]).To(BeEquivalentTo(ai0.Key()))
			Expect(g.Inputs["to"]["channel"]).To(BeEquivalentTo(0))
			Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Kept as a graph"),
				HaveField("Description", SatisfyAll(
					ContainSubstring("node to: "),
					ContainSubstring("keeps working as it is"),
				)),
			)))
		})

		DescribeTable("Should keep the graph, and name nothing, when the importer may "+
			"not retrieve", func(
			ctx SpecContext,
			hidden func(SpecContext, *service.Layer) resource.ID,
		) {
			l := upgrade(ctx)
			id := hidden(ctx, l)
			allows = func(_ access.Action, r resource.ID) bool { return r != id }
			g := connect(node("on", ai0), node("write", ai1))
			Expect(graphOf(ctx, importGraph(ctx, l, g)).Edges).To(Equal(g.Edges))
			Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
				HaveField("Message", "Kept as a graph"),
				HaveField("Description", SatisfyAll(
					ContainSubstring("the importer may not read each channel"),
					Not(ContainSubstring("ai_")),
					Not(ContainSubstring("stand")),
				)),
			)))
		},
			Entry("a channel", func(SpecContext, *service.Layer) resource.ID {
				return channel.ResourceID(ai1.Key())
			}),
			Entry("the folder of a channel", func(
				ctx SpecContext, l *service.Layer,
			) resource.ID {
				putInFolder(ctx, l, ai1.Key())
				var c channel.Channel
				Expect(l.Channel.NewRetrieve().
					Where(channel.MatchKeys(ai1.Key())).
					Entry(&c).
					Exec(ctx, n.DB)).To(Succeed())
				return group.ResourceID(*c.Group)
			}),
		)

		It("Should name no channel that the importer may not retrieve in the error of "+
			"a function", func(ctx SpecContext) {
			l := upgrade(ctx)
			allows = func(_ access.Action, r resource.ID) bool {
				return r != channel.ResourceID(ai1.Key())
			}
			g := connect(node("on", ai0), node("write", ai0))
			g.Functions = ir.Functions{{
				Key: "f",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
				Body: ir.Body{Raw: "{\n\treturn ai_2\n}"},
			}}
			Expect(graphOf(ctx, importGraph(ctx, l, g)).Edges).To(Equal(g.Edges))
			reports := told(ctx, l, "pump")
			Expect(reports).To(ContainElement(SatisfyAll(
				HaveField("Message", "Kept as a graph"),
				HaveField("Description", ContainSubstring("ai_2")),
			)))
			Expect(reports).To(HaveEach(
				HaveField("Description", Not(ContainSubstring("ai_1"))),
			))
		})

		It("Should keep the graph of a file of this version, with no status", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			g := connect(node("on", ai0), node("write", ai1))
			key := importSource(
				ctx, l, after, svcarc.Source{Variant: svcarc.GraphSource{Graph: g}},
			)
			Expect(graphOf(ctx, key).Inputs).To(Equal(g.Inputs))
			Expect(told(ctx, l, "pump")).To(BeEmpty())
		})

		It(
			"Should keep the graph, and say so, when the Core refuses a new channel",
			func(
				ctx SpecContext,
			) {
				l := upgrade(ctx)
				env := fileOf(before, arcv4.Source{Variant: arcv4.GraphSource{
					Graph: connect(node("on", stampIn), node("write", daqTime)),
				}})
				var id resource.ID
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					tx = fullTx{Tx: tx, err: license.ErrLicense}
					imp := session.NewImport(
						ctx,
						l.ImEx,
						l.Channel,
						tx,
						uuid.Nil(),
						nil,
					)
					write, err := imp.Decode(env, "pump.json")
					if err = errors.Combine(err, imp.Err()); err != nil {
						return err
					}
					id, err = write(ctx, tx, imex.ImportOptions{Allows: allows})
					return err
				})).To(Succeed())
				Expect(graphOf(ctx, uuid.MustParse(id.Key)).Edges).To(HaveLen(1))
				Expect(told(ctx, l, "pump")).To(HaveExactElements(
					HaveField(
						"Message",
						"Failed to move to the time of a data channel",
					),
					HaveField("Message", "Kept as a graph"),
				))
			},
		)

		It("Should fail, and store nothing, when a read of the conversion fails", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			env := fileOf(before, arcv4.Source{Variant: arcv4.GraphSource{
				Graph: connect(node("on", ai0), node("write", ai1)),
			}})
			// importAfter imports env with a Tx that fails each read after the first
			// left, and returns how many reads of left are over.
			importAfter := func(left int) (int, error) {
				err := n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					imp := session.NewImport(
						ctx,
						l.ImEx,
						l.Channel,
						tx,
						uuid.Nil(),
						nil,
					)
					write, err := imp.Decode(env, "pump.json")
					if err = errors.Combine(err, imp.Err()); err != nil {
						return err
					}
					failing := &unreadableTx{Tx: tx, left: left}
					defer func() { left = failing.left }()
					_, err = write(ctx, failing, imex.ImportOptions{Allows: allows})
					return err
				})
				return left, err
			}
			const enough = 10000
			for reads := range enough {
				left, err := importAfter(reads)
				if left >= 0 {
					Expect(err).ToNot(HaveOccurred())
					break
				}
				Expect(err).To(MatchError(errRead), "read %d", reads+1)
				Expect(arcCount(ctx)).To(BeZero())
			}
			Expect(arcCount(ctx)).To(Equal(1))
		})

		graphFile := func(g graph.Graph) string {
			GinkgoHelper()
			return string(MustSucceed(json.Marshal(map[string]any{
				"version": before,
				"type":    "arc-automation",
				"name":    "pump",
				"source":  arcv4.Source{Variant: arcv4.GraphSource{Graph: g}},
			})))
		}

		DescribeTable("Should plan the move of its link and write nothing", func(
			ctx SpecContext,
			build func() graph.Graph,
			effect impact.Effect,
			path string,
		) {
			l := upgrade(ctx)
			channels := names(ctx, l)
			file := graphFile(build())
			plan := MustSucceed(session.PlanImport(
				ctx,
				l.ImEx,
				l.Channel,
				l.Resource,
				n.DB,
				session.File{
					Text: file,
					Options: imex.ImportOptions{
						Filename: "pump.json",
						Allows:   allows,
						Retrievable: func(resource.ID) bool {
							return true
						},
					},
				},
				impact.PlanOptions{},
			))
			Expect(names(ctx, l)).To(ConsistOf(channels))
			Expect(told(ctx, l, "pump")).To(BeEmpty())
			entry := MustBeOK(lo.Find(plan.Entries, func(e impact.Entry) bool {
				return e.Record == channel.ResourceID(daqTime.Key())
			}))
			Expect(entry.Effect).To(Equal(effect))
			Expect(entry.Choices).To(BeEmpty())
			if path == "" {
				Expect(entry.Path).To(BeNil())
			} else {
				Expect(entry.Path).To(HaveValue(Equal(path)))
			}
		},
			Entry("for a read", func() graph.Graph {
				return connect(node("on", daqTime), node("write", ai0))
			}, impact.EffectRetarget, ""),
			Entry("for a read with one data channel that the importer may see",
				func() graph.Graph {
					allows = func(_ access.Action, id resource.ID) bool {
						return id != channel.ResourceID(ai1.Key())
					}
					return connect(node("on", daqTime), node("write", ai0))
				}, impact.EffectRetarget, "ai_0"),
			Entry("for marks", func() graph.Graph {
				return connect(node("on", ai0), node("write", daqTime))
			}, impact.EffectRetarget, "daq_time_extra"),
			Entry("for marks that the importer may not create a channel for",
				func() graph.Graph {
					allows = func(a access.Action, _ resource.ID) bool {
						return a != access.ActionCreate
					}
					return connect(node("on", ai0), node("write", daqTime))
				}, impact.EffectDrop, ""),
		)

		// The source of the times is the data channel with the newest sample.
		DescribeTable(
			"Should apply its plan after a new sample on the other channel",
			func(
				ctx SpecContext,
				file func(SpecContext, *service.Layer) (string, resource.ID),
			) {
				l := upgrade(ctx)
				sample := func(key channel.Key, at telem.TimeStamp) {
					GinkgoHelper()
					w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{key},
						Start:          at * telem.SecondTS,
						ControlSubject: control.Subject{Name: "person"},
					}))
					Expect(w.Write(frame.NewMulti(
						channel.Keys{w.Clocks()[key], key},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(at),
							telem.NewSeriesV[float32](1),
						},
					))).To(BeTrue())
					MustSucceed2(w.Commit())
					Expect(w.Close()).To(Succeed())
				}
				text, parent := file(ctx, l)
				f := session.File{
					Text: text,
					Options: imex.ImportOptions{
						Filename:    "pump.json",
						Parent:      parent,
						Allows:      allows,
						Retrievable: func(resource.ID) bool { return true },
					},
				}
				sample(ai1.Key(), 10)
				plan := MustSucceed(session.PlanImport(
					ctx, l.ImEx, l.Channel, l.Resource, n.DB, f, impact.PlanOptions{},
				))
				Expect(plan.Entries).To(ContainElement(SatisfyAll(
					HaveField("Record", channel.ResourceID(daqTime.Key())),
					HaveField("Effect", impact.EffectRetarget),
				)))
				sample(ai0.Key(), 20)
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := session.ApplyImport(
						ctx,
						l.ImEx,
						l.Channel,
						l.Resource,
						l.Status,
						alamos.Instrumentation{},
						tx,
						f,
						impact.ApplyOptions{Token: plan.Token},
					)
					return err
				})).To(Succeed())
			},
			Entry(
				"for a read",
				func(SpecContext, *service.Layer) (string, resource.ID) {
					return graphFile(connect(node("on", daqTime), node("write", ai0))),
						resource.ID{}
				},
			),
			Entry("for marks, with the data in two folders", func(
				ctx SpecContext, l *service.Layer,
			) (string, resource.ID) {
				putInFolder(ctx, l, ai1.Key())
				return graphFile(connect(node("on", ai0), node("write", daqTime))),
					resource.ID{}
			}),
			Entry("for a log, with the folder of the time channel gone", func(
				ctx SpecContext, l *service.Layer,
			) (string, resource.ID) {
				putInFolder(ctx, l, ai1.Key())
				Expect(gorp.NewUpdate[channel.Key, *channel.RetiredClock]().
					Where(gorp.MatchKeys[channel.Key, *channel.RetiredClock](
						daqTime.Key(),
					)).
					Change(func(
						_ gorp.Context, c *channel.RetiredClock,
					) *channel.RetiredClock {
						c.Path = "gone." + c.Path
						return c
					}).
					Exec(ctx, n.DB)).To(Succeed())
				proj := project.Project{Name: "Stand"}
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return l.Project.NewWriter(tx).Create(ctx, &proj)
				})).To(Succeed())
				return string(MustSucceed(json.Marshal(map[string]any{
					"version":  5,
					"type":     "log",
					"name":     "times",
					"channels": []any{map[string]any{"channel": daqTime.Key()}},
				}))), project.ResourceID(proj.Key)
			}),
		)
	})

	It("Should keep a text of this version that names the time channel, with no status",
		func(ctx SpecContext) {
			l := upgrade(ctx)
			Expect(importText(ctx, l, after, "daq_time -> stamp_in")).
				To(Equal("daq_time -> stamp_in"))
			Expect(told(ctx, l, "pump")).To(BeEmpty())
		})

	It("Should create the channel for marks in the folder of the data", func(
		ctx SpecContext,
	) {
		l := upgrade(ctx)
		putInFolder(ctx, l, ai0.Key(), ai1.Key())
		Expect(importText(ctx, l, before, "stamp_in -> daq_time")).
			To(Equal("stamp_in -> stand.daq_time_extra"))
		// A second file finds that channel.
		Expect(importText(ctx, l, before, "stamp_in -> daq_time")).
			To(Equal("stamp_in -> stand.daq_time_extra"))
		Expect(lo.Count(names(ctx, l), "daq_time_extra")).To(Equal(1))
		Expect(importText(ctx, l, before, "daq_time -> stamp_in")).
			To(Equal("import time\n\ntime.of(stand.ai_1) -> stamp_in"))
	})

	Describe("the channel for marks", func() {
		const marks = "stamp_in -> daq_time"
		// recorded returns the channel for marks in the RetiredClock of daq_time.
		recorded := func(ctx context.Context) *channel.Key {
			GinkgoHelper()
			clock := MustSucceed(channel.RetiredClocks(ctx, n.DB))[daqTime.Key()]
			Expect(clock.CopyOwed()).To(BeFalse())
			return clock.Extra
		}

		It("Should be the one that the upgrade made for the same text", func(
			ctx SpecContext,
		) {
			key := storeArcV062(ctx, n, marks)
			l := upgrade(ctx)
			Expect(sourceOf(ctx, n, key)).To(Equal("stamp_in -> daq_time_extra"))
			Expect(importText(ctx, l, before, marks)).
				To(Equal("stamp_in -> daq_time_extra"))
			Expect(lo.Count(names(ctx, l), "daq_time_extra")).To(Equal(1))
		})

		It("Should be the same after a second start, with no old times", func(
			ctx SpecContext,
		) {
			write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3), ai0, ai1)
			l := MustSucceed(layer.Open(ctx, n))
			Expect(importText(ctx, l, before, marks)).
				To(Equal("stamp_in -> daq_time_extra"))
			extra := recorded(ctx)
			// The stamps of the deleted samples then time no channel.
			Expect(n.Framer.DeleteTimeRange(
				ctx, channel.Keys{ai0.Key(), ai1.Key()}, telem.TimeRangeMax,
			)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			l = MustOpenContext(layer.Open(ctx, n))
			Expect(importText(ctx, l, before, marks)).
				To(Equal("stamp_in -> daq_time_extra"))
			Expect(recorded(ctx)).To(Equal(extra))
			Expect(lo.Count(names(ctx, l), "daq_time_extra")).To(Equal(1))
			Expect(stampsAt(ctx, n, l, "daq_time_extra")).To(BeEmpty())
		})

		It("Should not be a channel of a person beside the data", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
					Name: "daq_time_extra", DataType: telem.TimestampT, Virtual: true,
				})
			})).To(Succeed())
			for range 2 {
				Expect(importText(ctx, l, before, marks)).
					To(Equal("stamp_in -> daq_time_extra_2"))
			}
		})

		DescribeTable("Should be a new one when the recorded one", func(
			ctx SpecContext,
			change func(context.Context, gorp.Tx, channel.Key) error,
			want string,
		) {
			l := upgrade(ctx)
			importText(ctx, l, before, marks)
			old := *recorded(ctx)
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return change(ctx, tx, old)
			})).To(Succeed())
			for range 2 {
				Expect(importText(ctx, l, before, marks)).
					To(Equal("stamp_in -> " + want))
			}
			Expect(recorded(ctx)).To(HaveValue(Not(Equal(old))))
		},
			Entry("is deleted", func(
				ctx context.Context, tx gorp.Tx, key channel.Key,
			) error {
				return gorp.NewDelete[channel.Key, *channel.Channel]().
					Where(gorp.MatchKeys[channel.Key, *channel.Channel](key)).
					Exec(ctx, tx)
			}, "daq_time_extra"),
			Entry("holds no times any more", func(
				ctx context.Context, tx gorp.Tx, key channel.Key,
			) error {
				return gorp.NewUpdate[channel.Key, *channel.Channel]().
					Where(gorp.MatchKeys[channel.Key, *channel.Channel](key)).
					Change(func(_ gorp.Context, c *channel.Channel) *channel.Channel {
						c.DataType = telem.Float32T
						return c
					}).
					Exec(ctx, tx)
			}, "daq_time_extra_2"),
		)

		It("Should be a new one for a person who may not see the recorded one", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			importText(ctx, l, before, marks)
			extra := recorded(ctx)
			allows = func(_ access.Action, id resource.ID) bool {
				return id != channel.ResourceID(*extra)
			}
			Expect(importText(ctx, l, before, marks)).
				To(Equal("stamp_in -> daq_time_extra_2"))
			Expect(recorded(ctx)).To(Equal(extra))
		})

		It("Should leave the record when a copy to a deleted one is still to do", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			importText(ctx, l, before, marks)
			old := *recorded(ctx)
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return errors.Combine(
					gorp.NewDelete[channel.Key, *channel.Channel]().
						Where(gorp.MatchKeys[channel.Key, *channel.Channel](old)).
						Exec(ctx, tx),
					gorp.NewUpdate[channel.Key, *channel.RetiredClock]().
						Where(gorp.MatchKeys[channel.Key, *channel.RetiredClock](
							daqTime.Key(),
						)).
						Change(func(
							_ gorp.Context, c *channel.RetiredClock,
						) *channel.RetiredClock {
							c.Copied = false
							return c
						}).
						Exec(ctx, tx),
				)
			})).To(Succeed())
			Expect(importText(ctx, l, before, marks)).
				To(Equal("stamp_in -> daq_time_extra"))
			Expect(MustSucceed(channel.RetiredClocks(ctx, n.DB))[daqTime.Key()]).
				To(SatisfyAll(
					HaveField("Extra", HaveValue(Equal(old))),
					HaveField("Copied", BeFalse()),
				))
		})

		// importFull imports a file of marks in a transaction in which each write of a
		// channel fails with full.
		importFull := func(ctx context.Context, l *service.Layer, full error) (
			id resource.ID, err error,
		) {
			err = n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				tx = fullTx{Tx: tx, err: full}
				imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), nil)
				write, err := imp.Decode(fileOf(before, textOf(marks)), "pump.json")
				if err = errors.Combine(err, imp.Err()); err != nil {
					return err
				}
				id, err = write(ctx, tx, imex.ImportOptions{Allows: allows})
				return err
			})
			return id, err
		}

		DescribeTable(
			"Should keep the text, with a warning, when the Core refuses it",
			func(ctx SpecContext, refusal error, cause string) {
				l := upgrade(ctx)
				id := MustSucceed(importFull(ctx, l, refusal))
				Expect(sourceOf(ctx, n, uuid.MustParse(id.Key))).To(Equal(marks))
				Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField(
						"Message",
						"Failed to move to the time of a data channel",
					),
					HaveField("Description", HaveSuffix("The cause: "+cause)),
				)))
				Expect(names(ctx, l)).ToNot(ContainElement("daq_time_extra"))
			},
			Entry(
				"for the license",
				errors.Wrap(license.ErrLicense, "too many channels"),
				"Too many channels: "+license.ErrLicense.Error()+".",
			),
			Entry(
				"for its name",
				errors.Wrap(validate.ErrValidation, "name is taken"),
				"Name is taken.",
			),
		)

		It("Should fail the import when storage cannot take it", func(ctx SpecContext) {
			l := upgrade(ctx)
			full := errors.New("no space left")
			Expect(importFull(ctx, l, full)).Error().To(MatchError(full))
			Expect(told(ctx, l, "pump")).To(BeEmpty())
		})
	})

	Describe("Import route", func() {
		// importAs imports a file of raw through the route, as a user who may import an
		// Arc, retrieve each channel and folder, and do what rights hold.
		importAs := func(
			ctx context.Context,
			l *service.Layer,
			raw string,
			rights map[access.Action][]resource.ID,
		) string {
			GinkgoHelper()
			grants := map[access.Action][]resource.ID{
				access.ActionCreate: {{Type: resource.TypeArc}},
				access.ActionRetrieve: {
					{Type: resource.TypeChannel}, {Type: resource.TypeGroup},
				},
				access.ActionUpdate: {{Type: resource.TypeArcFolder}},
			}
			for action, objects := range rights {
				grants[action] = append(grants[action], objects...)
			}
			id := importThroughRoute(
				ctx,
				n,
				l,
				fileOf(before, textOf(raw)),
				`{"filename":"pump.json"}`,
				grants,
			)
			return sourceOf(ctx, n, uuid.MustParse(id.Key))
		}
		var (
			anyChannel = resource.ID{Type: resource.TypeChannel}
			anyFolder  = resource.ID{Type: resource.TypeGroup}
			anyStatus  = resource.ID{Type: resource.TypeStatus}
		)

		It("Should create the channel for marks for a person with each right", func(
			ctx SpecContext,
		) {
			l := upgrade(ctx)
			putInFolder(ctx, l, ai0.Key(), ai1.Key())
			Expect(importAs(ctx, l, "stamp_in -> daq_time",
				map[access.Action][]resource.ID{
					access.ActionCreate: {anyChannel, anyStatus},
					access.ActionUpdate: {anyFolder},
				},
			)).To(Equal("stamp_in -> stand.daq_time_extra"))
			Expect(lo.Count(names(ctx, l), "daq_time_extra")).To(Equal(1))
		})

		DescribeTable("Should create no channel for marks when a person may not",
			func(
				ctx SpecContext,
				want string,
				rights map[access.Action][]resource.ID,
			) {
				l := upgrade(ctx)
				putInFolder(ctx, l, ai0.Key(), ai1.Key())
				channels := names(ctx, l)
				Expect(importAs(ctx, l, "stamp_in -> daq_time", rights)).
					To(Equal("stamp_in -> daq_time"))
				Expect(names(ctx, l)).To(ConsistOf(channels))
				Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Description", ContainSubstring(want)),
				)))
				// A text that needs no new channel converts.
				Expect(importAs(ctx, l, "daq_time -> stamp_in", rights)).
					To(Equal("import time\n\ntime.of(stand.ai_1) -> stamp_in"))
			},
			Entry("create channels", "the right to create channels",
				map[access.Action][]resource.ID{
					access.ActionCreate: {anyStatus},
					access.ActionUpdate: {anyFolder},
				}),
			Entry("change the folder", "the right to change the folder",
				map[access.Action][]resource.ID{
					access.ActionCreate: {anyChannel, anyStatus},
				}),
		)

		It("Should log the warning for a person who may create no status", func(
			ctx SpecContext,
		) {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			l := upgrade(ctx, service.LayerConfig{Instrumentation: ins})
			Expect(importAs(ctx, l, "stamp_in -> daq_time", nil)).
				To(Equal("stamp_in -> daq_time"))
			Expect(told(ctx, l, "pump")).To(BeEmpty())
			Expect(logs.FilterMessage("Failed to move to the time of a data channel").
				All()).To(HaveExactElements(
				HaveField("ContextMap()", HaveKeyWithValue("name", "pump")),
			))
		})
	})

	It("Should move the time channel of a calculation", func(ctx SpecContext) {
		l := upgrade(ctx)
		Expect(names(ctx, l)).ToNot(ContainElement("doubled_time"))
		Expect(importText(ctx, l, before, "doubled_time -> stamp_in")).
			To(Equal("import time\n\ntime.of(doubled) -> stamp_in"))
	})

	It("Should keep a time channel that the upgrade made a calculated channel", func(
		ctx SpecContext,
	) {
		const raw = "doubled_time -> stamp_in"
		stored := storeArcV062(ctx, n, raw)
		l := upgrade(ctx)
		Expect(sourceOf(ctx, n, stored)).To(Equal(raw))
		channels := names(ctx, l)
		Expect(channels).To(ContainElement("doubled_time"))
		Expect(importText(ctx, l, before, raw)).To(Equal(raw))
		Expect(told(ctx, l, "pump")).To(BeEmpty())

		proj := project.Project{Name: "Stand"}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		// The file is a log that a v0.62 Core exported, with the key of this store. Its
		// other keys are of no channel here.
		file := MustSucceed(os.ReadFile(filepath.Join(
			"testdata", "released", "v0.62.1", "log_index_log.json",
		)))
		const exported = "1048584"
		Expect(string(file)).To(ContainSubstring(exported))
		key := strconv.FormatUint(uint64(doubledTime.Key()), 10)
		var env imex.Envelope
		Expect(json.Unmarshal(
			[]byte(strings.Replace(string(file), exported, key, 1)), &env,
		)).To(Succeed())
		id := importInto(ctx, l, project.ResourceID(proj.Key), env)
		uses := MustSucceed(
			l.Channel.Uses(ctx, n.DB, channel.Keys{doubledTime.Key()}),
		)
		Expect(uses[0]).To(ContainElement(
			HaveField("Holder.Key", id.Key),
		))
		Expect(told(ctx, l, "index log")).To(BeEmpty())
		Expect(names(ctx, l)).To(ConsistOf(channels))
	})

	It("Should name no channel that the importer may not retrieve", func(
		ctx SpecContext,
	) {
		l := upgrade(ctx)
		allows = func(a access.Action, id resource.ID) bool {
			return a != access.ActionRetrieve || id.Type != resource.TypeChannel ||
				id.Key != ai1.Key().String()
		}
		Expect(importText(ctx, l, before, "daq_time -> stamp_in")).
			To(Equal("import time\n\ntime.of(ai_0) -> stamp_in"))
		allows = nil
		Expect(importText(ctx, l, before, "daq_time -> stamp_in")).
			To(Equal("daq_time -> stamp_in"))
		Expect(told(ctx, l, "pump")).ToNot(ContainElement(
			HaveField("Description", ContainSubstring("ai_1")),
		))
		Expect(told(ctx, l, "pump_2")).To(BeEmpty())
	})

	It("Should keep a name that a new channel took, and warn once", func(
		ctx SpecContext,
	) {
		l := upgrade(ctx)
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
				Name: "daq_time", DataType: telem.TimestampT, Virtual: true,
			})
		})).To(Succeed())
		Expect(importText(ctx, l, before, "daq_time -> stamp_in")).
			To(Equal("daq_time -> stamp_in"))
		Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Kept a channel name that several channels hold"),
			HaveField("Description", ContainSubstring(
				"which 2 channels hold. A file from an older Core cannot tell which one "+
					"it means, so the import kept the name. It reads the top-level "+
					"channel, as a bare name now does. To read another, use its path. "+
					"One of them was a time channel that is gone.",
			)),
		)))
	})

	It("Should take the calculated channel of the name for the time channel", func(
		ctx SpecContext,
	) {
		l := upgrade(ctx)
		calculateTime(ctx, l)
		Expect(importText(ctx, l, before, "daq_time -> stamp_in")).
			To(Equal("import time\n\ntime.of(ai_1) -> stamp_in"))
		Expect(told(ctx, l, "pump")).To(HaveLen(1))
	})

	DescribeTable(
		"Should stop a text at a name that a calculated channel now has",
		func(
			ctx SpecContext,
			raw, cause string,
		) {
			l := upgrade(ctx)
			calculateTime(ctx, l)
			key := importSource(ctx, l, before, textOf(raw))
			Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Description", ContainSubstring("`daq_time`")),
			)))
			Expect(l.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring(cause)))
		},
		Entry("for a write",
			"func log() {\n\tai_0 = trig\n\tdaq_time = stamp_in\n}\ntrig -> log()",
			"daq_time"),
		Entry("for a level",
			"import control\n\ntrig -> ai_0\n"+
				"u8(trig) -> control.set_authority(value=100, channel=daq_time)\n"+
				"u8(stamp_in > 0) -> control.set_authority(value=50, channel=ai_0)",
			"read-only write"),
	)

	It("Should keep a text on a time channel that stays", func(ctx SpecContext) {
		// Only the time channel has samples, so it stays with them.
		write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3))
		stored := storeArcV062(ctx, n, "daq_time -> stamp_in")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, stored)).To(Equal("daq_time -> stamp_in"))
		Expect(importText(ctx, l, before, "daq_time -> stamp_in")).
			To(Equal("daq_time -> stamp_in"))
		Expect(told(ctx, l, "pump")).To(Equal(told(ctx, l, "text")))
	})

	DescribeTable("Should find a time channel in a folder", func(
		ctx SpecContext,
		raw, want, message, description string,
	) {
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
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(importText(ctx, l, before, raw)).To(Equal(want))
		Expect(told(ctx, l, "pump")).To(HaveExactElements(SatisfyAll(
			HaveField("Message", message),
			HaveField("Description", ContainSubstring(description)),
		)))
	},
		Entry("by its quoted path",
			"'Stand A.clock' -> stamp_in",
			"import time\n\ntime.of('Stand A.pressure') -> stamp_in",
			"Moved to the time of a data channel",
			"clock"),
		Entry(
			"but not by a name that two folders have",
			"clock -> stamp_in",
			"clock -> stamp_in",
			"Kept a channel name that several channels hold",
			"which 2 channels hold. A file from an older Core cannot tell which one it "+
				"means, so the import kept the name. Each of them was a time channel "+
				"that is gone, so the Arc does not compile until its text reads the "+
				"time of a data channel, such as `time.of(ai_0)`.",
		),
	)

	It("Should name each name that no channel of this Core has", func(ctx SpecContext) {
		l := upgrade(ctx)
		const raw = "trig -> ai_0\nlab_time -> stamp_in\nlab_time -> stamp_in"
		Expect(importText(ctx, l, before, raw)).To(Equal(raw))
		Expect(told(ctx, l, "pump")).To(Equal([]report{
			{
				status.VariantWarning,
				"Names a channel that this Core does not have",
				"The Arc does not start until you change this: `lab_time` on line 2. Create " +
					"the channel. If it was a time channel, write `time.of` and a data " +
					"channel in its place, such as `time.of(ai_0)`.",
			},
		}))
		Expect(importText(ctx, l, after, raw)).To(Equal(raw))
		Expect(told(ctx, l, "pump_2")).To(BeEmpty())
	})
})
