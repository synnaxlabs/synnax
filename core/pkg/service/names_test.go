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
	"bytes"
	"context"
	"slices"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	folderv0 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupversions "github.com/synnaxlabs/synnax/pkg/service/group/versions"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	groupv2 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// markAppliedBefore records each step of chain before the step with key next as applied
// in namespace, as a v0.62 Core left it.
func markAppliedBefore(
	ctx context.Context,
	db *gorp.DB,
	namespace string,
	chain []gorp.Migration,
	next string,
) {
	GinkgoHelper()
	end := slices.IndexFunc(
		chain,
		func(m gorp.Migration) bool { return m.Key() == next },
	)
	Expect(end).To(BeNumerically(">", 0))
	keys := make([]string, end)
	for i, m := range chain[:end] {
		keys[i] = m.Key()
	}
	markApplied(ctx, db, namespace, keys...)
}

// hostKeyV062 returns the key that a v0.62 Core gave to channel i of the host, which
// counts from 1.
func hostKeyV062(n testutil.Node, i distchannel.LocalKey) distchannel.Key {
	return distchannel.NewKey(n.Identity.HostKey, i)
}

// storeV062 makes n hold a store as a v0.62 Core left it: the chain steps before the
// name passes applied, a channel v1 record for each name, and the folders. edit changes
// the records before they are stored. It returns the records.
func storeV062(
	ctx context.Context,
	n testutil.Node,
	names []string,
	edit func([]channelv1.Channel),
	folders ...groupv1.Group,
) []channelv1.Channel {
	GinkgoHelper()
	markAppliedBefore(
		ctx,
		n.DB,
		"Channel",
		channelversions.NewMigrations(1),
		"v63_channel_name_rule",
	)
	markAppliedBefore(
		ctx,
		n.DB,
		"Group",
		groupversions.Migrations,
		groupv2.Migration.Key(),
	)
	alloc := make([]distchannel.Channel, len(names))
	for i, name := range names {
		alloc[i] = distchannel.Channel{
			Name:    name,
			RawKey:  distchannel.FreeKey,
			Virtual: true,
		}
	}
	keys := MustSucceed(n.CreateChannels(ctx, alloc))
	stored := make([]channelv1.Channel, len(keys))
	for i, k := range keys {
		stored[i] = channelv1.Channel{
			Name:        k.Name,
			Leaseholder: node.KeyFree,
			LocalKey:    k.Key().LocalKey(),
			DataType:    telem.Float32T,
			Virtual:     true,
		}
	}
	edit(stored)
	Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
		Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
	Expect(
		gorp.WrapWriter[groupv1.Key, *groupv1.Group](
			n.DB,
		).Set(ctx, lo.ToSlicePtr(folders)...),
	).
		To(Succeed())
	return stored
}

// folder returns a top-level channel folder named name.
func folder(name string) groupv1.Group {
	return groupv1.Group{Key: uuid.New(), Name: name, Scope: resource.TypeChannel}
}

// storeArcs opens the Arc table of n once, as v0.62 did, and stores an Arc with each
// text source and one with a graph function of each body, in its root folder. It
// returns the keys of the Arcs.
func storeArcs(
	ctx context.Context,
	n testutil.Node,
	texts, bodies []string,
) []svcarc.Key {
	GinkgoHelper()
	statuses := MustSucceed(status.OpenService(ctx, status.ServiceConfig{DB: n.DB}))
	Expect(MustSucceed(svcarc.OpenTable(ctx, svcarc.TableConfig{
		DB: n.DB, Status: statuses,
	})).Close()).To(Succeed())
	Expect(statuses.Close()).To(Succeed())
	isRoot := func(_ gorp.Context, d *arcfolder.Folder) (bool, error) {
		return d.Parent == nil, nil
	}
	var root arcfolder.Folder
	Expect(gorp.BindValue(gorp.NewRetrieve[arcfolder.Key, *arcfolder.Folder]().
		Where(gorp.Match(isRoot)), &root).
		Exec(ctx, n.DB)).To(Succeed())
	arcs := make([]svcarc.Arc, 0, len(texts)+len(bodies))
	for _, raw := range texts {
		arcs = append(arcs, svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
			Key:    uuid.New(),
			Name:   "text",
			Folder: &root.Key,
			Source: svcarc.Source{Variant: svcarc.TextSource{
				Text: text.Text{Doc: text.Create(raw)},
			}},
		}}})
	}
	for _, body := range bodies {
		arcs = append(arcs, svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
			Key:    uuid.New(),
			Name:   "graph",
			Folder: &root.Key,
			Source: svcarc.Source{Variant: svcarc.GraphSource{Graph: graph.Graph{
				Functions: ir.Functions{{Key: "f", Body: ir.Body{Raw: body}}},
			}}},
		}}})
	}
	Expect(
		gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(ctx, lo.ToSlicePtr(arcs)...),
	).
		To(Succeed())
	keys := make([]svcarc.Key, len(arcs))
	for i, a := range arcs {
		keys[i] = a.Base().Key
	}
	return keys
}

// storeArcV062 makes n hold an Arc with the text source raw in the shape that a v0.62
// Core stored, with each v0.63 step of the Arc table still to run. It returns the key
// of the Arc.
func storeArcV062(ctx context.Context, n testutil.Node, raw string) svcarc.Key {
	GinkgoHelper()
	return storeNamedArcV062(ctx, n, "text", arcv4.Source{Variant: arcv4.TextSource{
		Text: text.Text{Doc: text.Create(raw)},
	}})
}

// storeNamedArcV062 is storeArcV062 for any name and source.
func storeNamedArcV062(
	ctx context.Context,
	n testutil.Node,
	name string,
	source arcv4.Source,
) svcarc.Key {
	GinkgoHelper()
	markAppliedBefore(
		ctx,
		n.DB,
		"Arc",
		arcversions.NewMigrations(uuid.Nil(), nil),
		"v61_arcs_root_directory",
	)
	a := arcv4.Arc{Variant: arcv4.AutomationArc{Base: arcv4.Base{
		Key:    uuid.New(),
		Name:   name,
		Source: source,
	}}}
	Expect(gorp.WrapWriter[arcv4.Key, *arcv4.Arc](n.DB).Set(ctx, &a)).To(Succeed())
	return a.Base().Key
}

// foldersV062 is the prefix of each row of the Arc folder table of a v0.62 Core, which
// named a folder a directory.
const foldersV062 = "gorp.Directory"

// storeFoldersV062 stores folders under the table name that a v0.62 Core gave them.
func storeFoldersV062(
	ctx context.Context,
	n testutil.Node,
	folders ...folderv0.Directory,
) {
	GinkgoHelper()
	Expect(gorp.WrapWriter[folderv0.Key, *folderv0.Directory](n.DB).
		Set(ctx, lo.ToSlicePtr(folders)...)).To(Succeed())
	const from = "gorp.Folder"
	stored := rowsOf(ctx, n.DB, from)
	Expect(stored).To(HaveLen(len(folders)))
	Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
		for k, v := range stored {
			if err := tx.Delete(ctx, []byte(from+k)); err != nil {
				return err
			}
			if err := tx.Set(ctx, []byte(foldersV062+k), v); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
}

// rowsOf returns the value of each row of db whose key starts with prefix, by the rest
// of its key.
func rowsOf(ctx context.Context, db *gorp.DB, prefix string) map[string][]byte {
	GinkgoHelper()
	rows := make(map[string][]byte)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		itr, err := tx.OpenIterator(kv.IterPrefix([]byte(prefix)))
		if err != nil {
			return err
		}
		for itr.First(); itr.Valid(); itr.Next() {
			rows[string(itr.Key()[len(prefix):])] = bytes.Clone(itr.Value())
		}
		return itr.Close()
	})).To(Succeed())
	return rows
}

// storeModule opens the Arc table of n once, as v0.62 did, and stores a module with
// the text raw in its root folder. It returns the key of the module.
func storeModule(ctx context.Context, n testutil.Node, raw string) svcarc.Key {
	GinkgoHelper()
	keys := storeArcs(ctx, n, []string{raw}, nil)
	var a svcarc.Arc
	Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
		Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](keys[0])), &a).
		Exec(ctx, n.DB)).To(Succeed())
	b := a.Base()
	b.Name = "m"
	Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).
		Set(ctx, &svcarc.Arc{Variant: svcarc.ModuleArc{Base: b}})).To(Succeed())
	return b.Key
}

// sourceOf returns the text of the Arc with key, or the body of the function of a graph
// Arc, also when the upgrade wrote the graph as text.
func sourceOf(ctx context.Context, n testutil.Node, key svcarc.Key) string {
	GinkgoHelper()
	var a svcarc.Arc
	Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
		Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
		Exec(ctx, n.DB)).To(Succeed())
	switch src := a.Base().Source.Variant.(type) {
	case svcarc.TextSource:
		raw := src.Text.Materialize().Raw
		if a.Base().Name == "graph" {
			return graphBodies(raw)[0]
		}
		return raw
	case svcarc.GraphSource:
		return src.Graph.Functions[0].Body.Raw
	}
	Fail("unexpected source")
	return ""
}

// graphBodies returns the body of each function of a graph that the upgrade wrote as
// the text raw. The graphs of these specs hold no nodes, so no declaration has a list
// of triggers, and the body starts at the first brace after the inputs.
func graphBodies(raw string) []string {
	GinkgoHelper()
	decls := strings.Split("\n"+raw, "\nfunc ")[1:]
	bodies := make([]string, 0, len(decls))
	for _, decl := range decls {
		_, rest, ok := strings.Cut(decl, ")")
		Expect(ok).To(BeTrue(), raw)
		i := strings.Index(rest, "{")
		Expect(i).To(BeNumerically(">=", 0), raw)
		bodies = append(bodies, strings.TrimSpace(rest[i:]))
	}
	return bodies
}

// expressionOf returns the expression of the stored calculation that writes the channel
// with key.
func expressionOf(ctx context.Context, n testutil.Node, key channel.Key) string {
	GinkgoHelper()
	var c calculation.Calculation
	Expect(gorp.BindValue(gorp.NewRetrieve[calculation.Key, *calculation.Calculation]().
		Where(gorp.Match(func(_ gorp.Context, rec *calculation.Calculation) (bool, error) {
			return rec.Output == key, nil
		})),
		&c).
		Exec(ctx, n.DB)).To(Succeed())
	return c.Expression
}

// stampsAt returns the samples of the timestamp channel at path.
func stampsAt(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	path string,
) (stamps []telem.TimeStamp) {
	GinkgoHelper()
	var ch channel.Channel
	Expect(l.Channel.NewRetrieve().
		Where(channel.MatchPaths(path)).
		Entry(&ch).
		Exec(ctx, n.DB)).To(Succeed())
	Expect(ch.DataType).To(Equal(telem.TimestampT))
	it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   channel.Keys{ch.Key()},
		Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(it.Close()).To(Succeed()) }()
	for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
		telem.TimeSpanMax,
	) {
		for _, s := range it.Value().Get(ch.Key()).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
	}
	return stamps
}

// folderName returns the name of the stored channel folder with key.
func folderName(ctx context.Context, n testutil.Node, key group.Key) string {
	GinkgoHelper()
	var f group.Group
	Expect(gorp.BindValue(gorp.NewRetrieve[group.Key, *group.Group]().
		Where(gorp.MatchKeys[group.Key, *group.Group](key)), &f).
		Exec(ctx, n.DB)).To(Succeed())
	return f.Name
}

// namesOf returns the name of each stored channel by key.
func namesOf(
	ctx context.Context,
	n testutil.Node,
	stored []channelv1.Channel,
) map[channel.Key]string {
	GinkgoHelper()
	keys := make([]channel.Key, len(stored))
	for i, c := range stored {
		keys[i] = c.Key()
	}
	var chs []channel.Channel
	Expect(gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel]().
		Where(gorp.MatchKeys[channel.Key, *channel.Channel](keys...)), &chs).
		Exec(ctx, n.DB)).To(Succeed())
	names := make(map[channel.Key]string, len(chs))
	for _, c := range chs {
		names[c.Key()] = c.Name
	}
	return names
}

// renameStatuses returns each rename status by the name it reports.
func renameStatuses(
	ctx context.Context,
	n testutil.Node,
) map[string]status.Status[any] {
	GinkgoHelper()
	isRename := func(_ gorp.Context, s *status.Status[any]) (bool, error) {
		return s.Message == "Renamed channel" || s.Message == "Renamed folder" ||
			s.Message == "Kept an old channel name in text", nil
	}
	var statuses []status.Status[any]
	Expect(gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]]().
		Where(gorp.Match(isRename)), &statuses).
		Exec(ctx, n.DB)).To(Succeed())
	byName := make(map[string]status.Status[any], len(statuses))
	for _, s := range statuses {
		Expect(s.Variant).To(Equal(status.VariantWarning))
		byName[s.Name] = s
	}
	return byName
}

var _ = Describe("Name upgrade", func() {
	It("Should rename and report each name of a v0.62 store that a path cannot hold",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			rigs, rigs2, xy := folder("Rigs"), folder("Rigs"), folder("x.y")
			stored := storeV062(ctx, n, []string{
				"pt-01",
				"Stand A",
				"stand.pt",
				"pressure",
				"pressure",
				"a.b",
				"pt\xff",
			}, func(cs []channelv1.Channel) {
				cs[5].Group = &rigs.Key
			}, rigs, rigs2, xy)

			MustOpenContext(layer.Open(ctx, n))

			Expect(namesOf(ctx, n, stored)).To(Equal(map[channel.Key]string{
				stored[0].Key(): "pt-01",
				stored[1].Key(): "Stand A",
				stored[2].Key(): "stand_pt",
				stored[3].Key(): "pressure_2",
				stored[4].Key(): "pressure",
				stored[5].Key(): "a_b",
				stored[6].Key(): "pt�",
			}))
			var folders []group.Group
			Expect(gorp.BindValues(gorp.NewRetrieve[group.Key, *group.Group]().
				Where(gorp.MatchKeys[group.Key, *group.Group](
					rigs.Key,
					rigs2.Key,
					xy.Key,
				)), &folders).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(folders).To(ConsistOf(
				HaveField("Name", "Rigs"),
				HaveField("Name", "Rigs_2"),
				HaveField("Name", "x_y"),
			))
			statuses := renameStatuses(ctx, n)
			reported := make(map[string]string, len(statuses))
			for name, s := range statuses {
				reported[name] = s.Message
			}
			Expect(reported).To(Equal(map[string]string{
				"stand_pt":   "Renamed channel",
				"pressure_2": "Renamed channel",
				"a_b":        "Renamed channel",
				"pt�":        "Renamed channel",
				"Rigs_2":     "Renamed folder",
				"x_y":        "Renamed folder",
			}))
			Expect(statuses["stand_pt"].Description).To(Equal(
				`The upgrade renamed channel "stand.pt" to "stand_pt", because a '.' ` +
					"now separates the folders of a path, so a name cannot hold one. " +
					"Update each reference to the old name outside Synnax.",
			))
			Expect(statuses["pressure_2"].Description).To(Equal(
				`The upgrade renamed channel "pressure" to "pressure_2", because ` +
					"another channel in the same folder held the same name. Of those " +
					"channels, the one with the highest key kept the name, and text in " +
					"Synnax reads it. An older Core read any one of them by the name, in " +
					"no fixed order. Update each reference to the old name outside Synnax.",
			))
			Expect(statuses["pt�"].Description).To(ContainSubstring(
				"because the old name held bytes that are not valid text.",
			))
			Expect(statuses["Rigs_2"].Description).To(ContainSubstring(
				"because another folder beside it held the same name.",
			))
			Expect(MustSucceed(channelv1.StagedRenames(n.DB))).To(BeEmpty())
		})

	It("Should leave a repeated name on the channel with the highest key, and report "+
		"the rename of the other",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "pt", "calc", "out"},
				func(cs []channelv1.Channel) { cs[2].Expression = "return pt" },
			)
			bound, other := stored[1].Key(), stored[0].Key()
			Expect(bound).To(BeNumerically(">", other))
			l := MustOpenContext(layer.Open(ctx, n))
			names := namesOf(ctx, n, stored)
			Expect(names[bound]).To(Equal("pt"))
			Expect(names[other]).To(Equal("pt_2"))
			Expect(l.Calculation.Inputs(ctx, n.DB, channel.Keys{stored[2].Key()})).
				To(ConsistOf(bound))
			prog := MustSucceed(arc.CompileText(
				ctx,
				arc.Text{Raw: "pt -> out"},
				symboltestutil.NewRoot(resolver.New(l.Channel, n.DB, nil)),
			))
			deps := MustSucceed(runtime.NewDependencies(ctx, n.DB, l.Channel, prog))
			Expect(deps.Reads.Contains(bound)).To(BeTrue())
			Expect(deps.Reads.Contains(other)).To(BeFalse())
		})

	It("Should rename a folder that holds the name of a channel beside it",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			rigs := folder("Rigs")
			stored := storeV062(
				ctx,
				n,
				[]string{"Rigs"},
				func([]channelv1.Channel) {},
				rigs,
			)
			MustOpenContext(layer.Open(ctx, n))
			Expect(namesOf(ctx, n, stored)[stored[0].Key()]).To(Equal("Rigs"))
			Expect(folderName(ctx, n, rigs.Key)).To(Equal("Rigs_2"))
			Expect(renameStatuses(ctx, n)["Rigs_2"].Description).To(Equal(
				`The upgrade renamed folder "Rigs" to "Rigs_2", because a channel ` +
					"beside it held the same name. Update each reference to the old " +
					"name outside Synnax.",
			))
		})

	It("Should trim the name of a channel folder and report the rename", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		rigs, spaced := folder("Rigs"), folder("Rigs ")
		storeV062(
			ctx, n, []string{"pt"}, func([]channelv1.Channel) {}, rigs, spaced,
		)
		MustOpenContext(layer.Open(ctx, n))
		Expect(folderName(ctx, n, rigs.Key)).To(Equal("Rigs"))
		Expect(folderName(ctx, n, spaced.Key)).To(Equal("Rigs_2"))
		statuses := renameStatuses(ctx, n)
		Expect(statuses).To(HaveLen(1))
		Expect(statuses["Rigs_2"].Message).To(Equal("Renamed folder"))
		Expect(statuses["Rigs_2"].Description).To(Equal(
			`The upgrade renamed folder "Rigs " to "Rigs_2", because a name cannot ` +
				"start or end with whitespace. Update each reference to the old name " +
				"outside Synnax.",
		))
	})

	It("Should trim the name of a channel and write its new name into text", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{" pressure", "doubled ", "temp"},
			func(cs []channelv1.Channel) {
				cs[1].Expression = "return ' pressure' * 2"
			},
		)
		arcs := storeArcs(ctx, n, []string{"x := ' pressure' * temp"}, nil)
		MustOpenContext(layer.Open(ctx, n))
		Expect(namesOf(ctx, n, stored)).To(Equal(map[channel.Key]string{
			stored[0].Key(): "pressure",
			stored[1].Key(): "doubled",
			stored[2].Key(): "temp",
		}))
		Expect(expressionOf(ctx, n, stored[1].Key())).To(Equal("return 'pressure' * 2"))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := 'pressure' * temp"))
		statuses := renameStatuses(ctx, n)
		Expect(statuses).To(HaveLen(2))
		Expect(statuses["pressure"].Description).To(Equal(
			`The upgrade renamed channel " pressure" to "pressure", because a name ` +
				"cannot start or end with whitespace. Update each reference to the old " +
				"name outside Synnax.",
		))
	})

	It("Should move a top-level channel off the name of the Metrics folder and write "+
		"its new name into text", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		metrics := folder(channelv1.MetricsFolder)
		stored := storeV062(
			ctx,
			n,
			[]string{channelv1.MetricsFolder, "doubled"},
			func(cs []channelv1.Channel) { cs[1].Expression = "return Metrics * 2" },
			metrics,
		)
		arcs := storeArcs(
			ctx,
			n,
			[]string{"x := Metrics * 2"},
			[]string{"{ x := Metrics }"},
		)
		check := func() {
			GinkgoHelper()
			Expect(namesOf(ctx, n, stored)[stored[0].Key()]).To(Equal("Metrics_2"))
			Expect(folderName(ctx, n, metrics.Key)).To(Equal(channelv1.MetricsFolder))
			Expect(expressionOf(ctx, n, stored[1].Key())).
				To(Equal("return Metrics_2 * 2"))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := Metrics_2 * 2"))
			Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ x := Metrics_2 }"))
			statuses := renameStatuses(ctx, n)
			Expect(statuses).To(HaveLen(1))
			Expect(statuses["Metrics_2"].Description).To(Equal(
				`The upgrade renamed channel "Metrics" to "Metrics_2", because a ` +
					"folder beside it held the same name. Update each reference to the " +
					"old name outside Synnax.",
			))
		}
		first := MustSucceed(layer.Open(ctx, n))
		firstOpen := true
		DeferCleanup(func(ctx SpecContext) {
			if firstOpen {
				Expect(first.Close(ctx)).To(Succeed())
			}
		})
		check()
		firstOpen = false
		Expect(first.Close(ctx)).To(Succeed())
		MustOpenContext(layer.Open(ctx, n))
		check()
	})

	It("Should index the text that the upgrade rewrites, so a rename plan edits it",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{channelv1.MetricsFolder},
				func([]channelv1.Channel) {},
				folder(channelv1.MetricsFolder),
			)
			arcs := storeArcs(ctx, n, []string{"x := Metrics * 2"}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := Metrics_2 * 2"))
			key := stored[0].Key()
			planned := MustSucceed(l.Tree.Plan(
				ctx,
				n.DB,
				l.Tree.Rename(key, "cpu"),
				nil,
				impact.PlanOptions{},
			))
			Expect(planned.Entries).To(ContainElement(impact.Entry{
				Record: svcarc.ResourceID(arcs[0]),
				Effect: impact.EffectUpdateText,
			}))
		}, SpecTimeout(time.Minute))

	It("Should fail on a staged rename of a resource that is not a channel or a folder",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, nil, func([]channelv1.Channel) {})
			id := resource.ID{Type: resource.TypeTask, Key: "1"}
			Expect(
				channelv1.StageRename(
					ctx,
					n.DB,
					id,
					"t.1",
					channelv1.ReasonSeparator,
				),
			).
				To(Succeed())
			Expect(
				layer.Open(ctx, n),
			).Error().
				To(MatchError(ContainSubstring(
					"staged rename of task:1 is not of a channel or a folder",
				)))
		})

	It("Should fail on a staged rename of a channel that names no record",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, nil, func([]channelv1.Channel) {})
			id := resource.ID{Type: resource.TypeChannel, Key: "99999"}
			Expect(
				channelv1.StageRename(
					ctx,
					n.DB,
					id,
					"pt.1",
					channelv1.ReasonSeparator,
				),
			).
				To(Succeed())
			Expect(
				layer.Open(ctx, n),
			).Error().
				To(MatchError(ContainSubstring(
					"staged rename of channel:99999 names no record",
				)))
		})
})
