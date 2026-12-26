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
	"encoding/json/v2"
	"os"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The vectors pin the path that the TypeScript client builds to the path that the Core
// builds.
const pathVectorsPath = "../../../testdata/paths/vectors.json"

type pathCase struct {
	Name    string   `json:"name"`
	Folders []string `json:"folders"`
	Channel string   `json:"channel"`
	Path    string   `json:"path"`
}

type pathVectors struct {
	Description string     `json:"description"`
	Cases       []pathCase `json:"cases"`
}

var _ = Describe("Paths", Ordered, func() {
	var (
		db                *gorp.DB
		groupSvc          *group.Service
		svc               *channel.Service
		stand, sensors    string
		standKey          group.Key
		root, top, nested channel.Key
	)
	folder := func(tx gorp.Tx, ctx SpecContext, name string, parent *group.Key) group.Key {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		Expect(groupSvc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
		return g.Key
	}
	create := func(tx gorp.Tx, ctx SpecContext, name string, g *group.Key) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
		return ch.Key()
	}
	keysAt := func(ctx SpecContext, snap gorp.Snapshot, f channel.Filter) []channel.Key {
		GinkgoHelper()
		var chs []channel.Channel
		Expect(svc.NewRetrieve().Where(f).Entries(&chs).Exec(ctx, snap)).To(Succeed())
		return channel.KeysFromChannels(chs)
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		cfg, gs := serviceConfig(ctx, node, node.DB)
		groupSvc = gs
		svc = MustOpen(channel.OpenService(ctx, cfg))
		stand, sensors = UniqueChannelName(), UniqueChannelName()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			standKey = folder(tx, ctx, stand, nil)
			sensorsKey := folder(tx, ctx, sensors, &standKey)
			root = create(tx, ctx, UniqueChannelName(), nil)
			top = create(tx, ctx, UniqueChannelName(), &standKey)
			nested = create(tx, ctx, UniqueChannelName(), &sensorsKey)
			return nil
		})).To(Succeed())
	})

	Describe("VacantPlace", func() {
		It("Should return the folder and the name of a path that nothing holds", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			at, ok := MustSucceed2(svc.VacantPlace(ctx, db, stand+"."+name))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Group: &standKey, Name: name}))
			at, ok = MustSucceed2(svc.VacantPlace(ctx, db, name))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Name: name}))
		})

		It("Should number a name that a channel or a folder holds", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			held := UniqueChannelName()
			create(tx, ctx, held, &standKey)
			at, ok := MustSucceed2(svc.VacantPlace(ctx, tx, stand+"."+held))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Group: &standKey, Name: held + "_2"}))
			at, ok = MustSucceed2(svc.VacantPlace(ctx, tx, stand))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Name: stand + "_2"}))
		})

		It("Should number a Core-wide name past each project that holds it", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			held := UniqueChannelName()
			for _, name := range []string{held, held + "_2"} {
				// The Writer takes no channel folder at the top of a project, so the
				// spec stores each one with no check.
				Expect(gorp.WrapWriter[group.Key, *group.Group](tx).Set(
					ctx,
					&group.Group{
						Key:   uuid.New(),
						Name:  name,
						Scope: resource.TypeChannel,
						Parent: &resource.ID{
							Type: resource.TypeProject, Key: uuid.New().String(),
						},
					},
				)).To(Succeed())
			}
			at, ok := MustSucceed2(svc.VacantPlace(ctx, tx, held))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Name: held + "_3"}))
		})

		It("Should return false when a folder on the path does not exist", func(
			ctx SpecContext,
		) {
			at, ok := MustSucceed2(svc.VacantPlace(ctx, db, "no_folder.clock"))
			Expect(ok).To(BeFalse())
			Expect(at).To(BeZero())
		})
	})
	nameOf := func(ctx SpecContext, k channel.Key) string {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch.Name
	}

	It("Should find a channel at the top by its name alone", func(ctx SpecContext) {
		Expect(keysAt(ctx, db, channel.MatchPaths(nameOf(ctx, root)))).
			To(ConsistOf(root))
	})

	It(
		"Should find a channel in nested folders by its full path",
		func(ctx SpecContext) {
			Expect(keysAt(ctx, db, channel.MatchPaths(
				stand+"."+nameOf(ctx, top),
				stand+"."+sensors+"."+nameOf(ctx, nested),
			))).To(ConsistOf(top, nested))
		},
	)

	It("Should read a path that holds only digits as a name, and not as a key", func(
		ctx SpecContext,
	) {
		Expect(keysAt(ctx, db, channel.MatchPaths(
			root.String(),
			nested.String(),
			stand+"."+nameOf(ctx, top),
		))).To(ConsistOf(top))
	})

	It("Should match no channel in a folder by its name alone", func(ctx SpecContext) {
		Expect(keysAt(ctx, db, channel.MatchPaths(nameOf(ctx, top)))).To(BeEmpty())
	})

	It("Should match no channel by a path that skips a folder", func(ctx SpecContext) {
		Expect(keysAt(ctx, db, channel.MatchPaths(sensors+"."+nameOf(ctx, nested)))).
			To(BeEmpty())
	})

	It("Should match nothing at a folder, under a channel, or at no record", func(
		ctx SpecContext,
	) {
		Expect(keysAt(ctx, db, channel.MatchPaths(
			stand,
			stand+"."+sensors,
			nameOf(ctx, root)+".x",
			stand+".missing",
			"",
		))).To(BeEmpty())
	})

	Describe("MatchSiblings", func() {
		It("Should match a channel at the top by its name", func(ctx SpecContext) {
			Expect(keysAt(ctx, db, channel.MatchSiblings(
				group.Sibling{Name: nameOf(ctx, root)},
			))).To(ConsistOf(root))
		})

		It("Should match a channel in a folder by the folder and its name", func(
			ctx SpecContext,
		) {
			Expect(keysAt(ctx, db, channel.MatchSiblings(
				group.Sibling{Parent: standKey, Name: nameOf(ctx, top)},
			))).To(ConsistOf(top))
		})

		It("Should match no channel of the name in another folder", func(
			ctx SpecContext,
		) {
			Expect(keysAt(ctx, db, channel.MatchSiblings(
				group.Sibling{Parent: standKey, Name: nameOf(ctx, root)},
				group.Sibling{Name: nameOf(ctx, top)},
			))).To(BeEmpty())
		})
	})

	It("Should delete by name only the channel of the name that is not in a folder",
		func(ctx SpecContext) {
			name := UniqueChannelName()
			var atTop, inStand channel.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				atTop = create(tx, ctx, name, nil)
				inStand = create(tx, ctx, name, &standKey)
				return nil
			})).To(Succeed())
			places := channel.MatchSiblings(
				group.Sibling{Name: name},
				group.Sibling{Parent: standKey, Name: name},
			)
			Expect(keysAt(ctx, db, places)).To(ConsistOf(atTop, inStand))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).DeleteManyByNames(ctx, []string{name}, false)
			})).To(Succeed())
			Expect(keysAt(ctx, db, places)).To(ConsistOf(inStand))
		},
	)

	It("Should find a channel and a folder that its transaction staged", func(
		ctx SpecContext,
	) {
		name, dir := UniqueChannelName(), UniqueChannelName()
		tx := db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		k := create(tx, ctx, name, new(folder(tx, ctx, dir, nil)))
		Expect(keysAt(ctx, tx, channel.MatchPaths(dir+"."+name))).To(ConsistOf(k))
		Expect(keysAt(ctx, db, channel.MatchPaths(dir+"."+name))).To(BeEmpty())
	})

	It("Should match the eq and in of the path line of a Where", func(ctx SpecContext) {
		topPath := stand + "." + nameOf(ctx, top)
		eq := MustSucceed(channel.MatchWhere(channel.Where{
			Path: &filter.Set[string]{Eq: &topPath},
		}))
		Expect(keysAt(ctx, db, eq)).To(ConsistOf(top))
		in := MustSucceed(channel.MatchWhere(channel.Where{
			Path: &filter.Set[string]{In: []string{topPath, nameOf(ctx, root)}},
		}))
		Expect(keysAt(ctx, db, in)).To(ConsistOf(top, root))
		Expect(channel.MatchWhere(channel.Where{Path: &filter.Set[string]{}})).
			Error().To(MatchError(ContainSubstring("path")))
	})

	It("Should match no channel through a folder that AllowFolders refuses", func(
		ctx SpecContext,
	) {
		hidden := func(id resource.ID) bool { return id != group.ResourceID(standKey) }
		at := func(allowed func(resource.ID) bool, path string) []channel.Key {
			GinkgoHelper()
			var chs []channel.Channel
			Expect(svc.NewRetrieve().
				AllowFolders(allowed).
				Where(channel.MatchPaths(path)).
				Entries(&chs).
				Exec(ctx, db)).To(Succeed())
			return channel.KeysFromChannels(chs)
		}
		topPath := stand + "." + nameOf(ctx, top)
		Expect(at(hidden, topPath)).To(BeEmpty())
		Expect(at(hidden, stand+"."+sensors+"."+nameOf(ctx, nested))).To(BeEmpty())
		Expect(at(hidden, nameOf(ctx, root))).To(ConsistOf(root))
		all := func(resource.ID) bool { return true }
		Expect(at(all, topPath)).To(ConsistOf(top))
	})

	It("Should refuse a folder that AllowFolders refuses after Where", func(
		ctx SpecContext,
	) {
		hidden := func(id resource.ID) bool { return id != group.ResourceID(standKey) }
		var chs []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchPaths(stand+"."+nameOf(ctx, top))).
			AllowFolders(hidden).
			Entries(&chs).
			Exec(ctx, db)).To(Succeed())
		Expect(chs).To(BeEmpty())
	})

	It("Should return the folders and the name of each channel", func(
		ctx SpecContext,
	) {
		var chs []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(root, top, nested)).
			Entries(&chs).
			Exec(ctx, db)).To(Succeed())
		texts := channel.PathTexts(MustSucceed(channel.Paths(ctx, db, chs)))
		byKey := make(map[channel.Key]string, len(chs))
		for i, ch := range chs {
			byKey[ch.Key()] = texts[i]
		}
		Expect(byKey).To(Equal(map[channel.Key]string{
			root:   nameOf(ctx, root),
			top:    stand + "." + nameOf(ctx, top),
			nested: stand + "." + sensors + "." + nameOf(ctx, nested),
		}))
		Expect(channel.Paths(ctx, db, nil)).To(BeEmpty())
	})

	It("Should join the names of the folders and the channel of each path", func() {
		folders := group.Path{{Name: "stand"}, {Name: "sensors"}}
		Expect(channel.PathTexts([]channel.Path{
			{Folders: folders, Name: "pt_01"},
			{Name: "at_top"},
			{Folders: folders[:1], Name: "pt_02"},
		})).To(Equal([]string{"stand.sensors.pt_01", "at_top", "stand.pt_02"}))
		Expect(channel.PathTexts(nil)).To(BeEmpty())
	})

	It("Should find a path sent in another normal form", func(ctx SpecContext) {
		var name string
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			dir := folder(tx, ctx, "Å_"+stand, nil)
			name = UniqueChannelName()
			create(tx, ctx, name, &dir)
			return nil
		})).To(Succeed())
		decomposed := "Å_" + stand + "." + name
		w := channel.NormalizeWhere(channel.Where{
			Path: &filter.Set[string]{In: []string{decomposed}},
		})
		Expect(keysAt(ctx, db, MustSucceed(channel.MatchWhere(w)))).To(HaveLen(1))
	})

	var vectors pathVectors
	Expect(json.Unmarshal(
		MustSucceed(os.ReadFile(pathVectorsPath)),
		&vectors,
		json.RejectUnknownMembers(true),
	)).To(Succeed())
	Expect(vectors.Cases).ToNot(BeEmpty())
	DescribeTable(
		"Should build the path of each case that the TypeScript client shares",
		func(ctx SpecContext, i int, c pathCase) {
			top, suffix := UniqueChannelName(), "_"+strconv.Itoa(i)
			var key channel.Key
			want := top + "." + c.Path + suffix
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if len(c.Folders) == 0 {
					want = c.Path + suffix
					key = create(tx, ctx, c.Channel+suffix, nil)
					return nil
				}
				parent := folder(tx, ctx, top, nil)
				for _, name := range c.Folders {
					parent = folder(tx, ctx, name, &parent)
				}
				key = create(tx, ctx, c.Channel+suffix, &parent)
				return nil
			})).To(Succeed())
			var ch channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(key)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			paths := MustSucceed(channel.Paths(ctx, db, []channel.Channel{ch}))
			Expect(channel.PathTexts(paths)).To(Equal([]string{want}))
		},
		lo.Map(vectors.Cases, func(c pathCase, i int) TableEntry {
			return Entry(c.Name, i, c)
		}),
	)
})

var _ = Describe("Paths over stored duplicates", func() {
	It("Should find the top channel by its name and the other by its path", func(
		ctx SpecContext,
	) {
		fresh := testutil.NewNode(ctx)
		cfg, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
		dir := group.Group{Name: "stand", Scope: resource.TypeChannel}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &dir)
		})).To(Succeed())
		atTop := channel.Channel{
			Name:     "pt_01",
			RawKey:   distchannel.NewKey(node.KeyFree, 7),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		inFolder := atTop
		inFolder.RawKey, inFolder.Group = distchannel.NewKey(node.KeyFree, 8), &dir.Key
		createStored(ctx, fresh.DB, atTop, inFolder)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		at := func(path string) []channel.Key {
			GinkgoHelper()
			var chs []channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchPaths(path)).
				Entries(&chs).
				Exec(ctx, fresh.DB)).To(Succeed())
			return channel.KeysFromChannels(chs)
		}
		Expect(at("pt_01")).To(ConsistOf(atTop.Key()))
		Expect(at("stand.pt_01")).To(ConsistOf(inFolder.Key()))
	})
})

var _ = Describe("PathRename", func() {
	It("Should bind a name to the channel with the highest key and read its path", func(
		ctx SpecContext,
	) {
		fresh := testutil.NewNode(ctx)
		_, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
		dir := group.Group{Name: "stand", Scope: resource.TypeChannel}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &dir)
		})).To(Succeed())
		atTop := channel.Channel{
			Name:     "pt_01",
			RawKey:   distchannel.NewKey(node.KeyFree, 7),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		inFolder := atTop
		inFolder.RawKey, inFolder.Group = distchannel.NewKey(node.KeyFree, 8), &dir.Key
		createStored(ctx, fresh.DB, atTop, inFolder)
		renames := MustSucceed(channel.PathRename(
			ctx,
			fresh.DB,
			[]channel.Channel{atTop, inFolder},
		))
		Expect(MustBeOK(renames.Bound("pt_01"))).To(Equal(inFolder.Key()))
		Expect(MustBeOK(renames.Path(inFolder.Key()))).To(Equal("stand.pt_01"))
		_, folded := renames.Path(atTop.Key())
		Expect(folded).To(BeFalse())
		w := channelv1.Rewriter{Renames: renames, Ambient: stl.NewSymbols()}
		Expect(MustSucceed(w.Rewrite(ctx, channelv1.Source{
			Text: "return pt_01 * 2",
			Form: channelv1.FormCalculation,
		})).Text).To(Equal("return stand.pt_01 * 2"))
	})
})

var _ = Describe("ImportRename", func() {
	var (
		db           *gorp.DB
		stand, plant group.Group
	)
	BeforeEach(func(ctx SpecContext) {
		fresh := testutil.NewNode(ctx)
		db = fresh.DB
		_, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
		stand = group.Group{Name: "stand", Scope: resource.TypeChannel}
		plant = group.Group{Name: "plant", Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := groupSvc.NewWriter(tx)
			if err := w.Create(ctx, &stand); err != nil {
				return err
			}
			return w.Create(ctx, &plant)
		})).To(Succeed())
	})
	// stored stores a channel named pt_01 with localKey in folder, or at the top level
	// when folder is nil.
	stored := func(ctx SpecContext, localKey channel.LocalKey, folder *group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     "pt_01",
			RawKey:   distchannel.NewKey(node.KeyFree, localKey),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		if folder != nil {
			ch.Group = &folder.Key
		}
		createStored(ctx, db, ch)
		return ch
	}
	rewrite := func(ctx SpecContext, renames *channelv1.Renames) string {
		GinkgoHelper()
		w := channelv1.Rewriter{Renames: renames, Ambient: stl.NewSymbols()}
		return MustSucceed(w.Rewrite(ctx, channelv1.Source{
			Text: "return pt_01 * 2",
			Form: channelv1.FormCalculation,
		})).Text
	}

	It("Should write the path of the one channel that holds a name", func(
		ctx SpecContext,
	) {
		inFolder := stored(ctx, 7, &stand)
		renames := MustSucceed(channel.ImportRename(
			ctx,
			db,
			[]channel.Channel{inFolder},
		))
		Expect(MustBeOK(renames.Bound("pt_01"))).To(Equal(inFolder.Key()))
		Expect(rewrite(ctx, renames)).To(Equal("return stand.pt_01 * 2"))
	})

	It("Should bind the top-level channel of a name that a channel with a higher key "+
		"in a folder also holds, and keep the name", func(ctx SpecContext) {
		atTop, inFolder := stored(ctx, 7, nil), stored(ctx, 8, &stand)
		renames := MustSucceed(channel.ImportRename(
			ctx,
			db,
			[]channel.Channel{atTop, inFolder},
		))
		Expect(MustBeOK(renames.Bound("pt_01"))).To(Equal(atTop.Key()))
		_, folded := renames.Path(inFolder.Key())
		Expect(folded).To(BeFalse())
		Expect(rewrite(ctx, renames)).To(Equal("return pt_01 * 2"))
	})

	It("Should keep a name that channels in several folders hold, with no path", func(
		ctx SpecContext,
	) {
		inStand, inPlant := stored(ctx, 7, &stand), stored(ctx, 8, &plant)
		renames := MustSucceed(channel.ImportRename(
			ctx,
			db,
			[]channel.Channel{inStand, inPlant},
		))
		key := MustBeOK(renames.Bound("pt_01"))
		Expect(key).To(BeElementOf(inStand.Key(), inPlant.Key()))
		_, folded := renames.Path(key)
		Expect(folded).To(BeFalse())
		Expect(rewrite(ctx, renames)).To(Equal("return pt_01 * 2"))
	})
})

var _ = Describe("Create over stored duplicates", func() {
	var (
		db              *gorp.DB
		svc             *channel.Service
		dir             group.Group
		atTop, inFolder channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		fresh := testutil.NewNode(ctx)
		db = fresh.DB
		cfg, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
		dir = group.Group{Name: "stand", Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &dir)
		})).To(Succeed())
		atTop = channel.Channel{
			Name:     "pt_01",
			RawKey:   distchannel.NewKey(node.KeyFree, 7),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		inFolder = atTop
		inFolder.RawKey, inFolder.Group = distchannel.NewKey(node.KeyFree, 8), &dir.Key
		createStored(ctx, db, atTop, inFolder)
		svc = MustOpen(channel.OpenService(ctx, cfg))
	})

	It("Should retrieve a channel by its key before the namesake in its folder", func(
		ctx SpecContext,
	) {
		retrieveOrCreate := func(ch channel.Channel) channel.Key {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Create(ctx, &ch, channel.RetrieveIfNameExists())
			})).To(Succeed())
			return ch.Key()
		}
		Expect(retrieveOrCreate(atTop)).To(Equal(atTop.Key()))
		byKey := inFolder
		byKey.Group = nil
		Expect(retrieveOrCreate(byKey)).To(Equal(inFolder.Key()))
		byName := byKey
		byName.RawKey = channel.FreeKey
		Expect(retrieveOrCreate(byName)).To(Equal(atTop.Key()))
	})

	It("Should retrieve a channel by its key and the namesake at its place in one "+
		"create", func(ctx SpecContext) {
		byKey := inFolder
		byKey.Group = nil
		byName := byKey
		byName.RawKey = channel.FreeKey
		chs := []channel.Channel{byKey, byName}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				CreateMany(ctx, &chs, channel.RetrieveIfNameExists())
		})).To(Succeed())
		Expect(channel.KeysFromChannels(chs)).
			To(Equal(channel.Keys{inFolder.Key(), atTop.Key()}))
	})

	It("Should refuse a create that names one stored channel twice by its key", func(
		ctx SpecContext,
	) {
		byKey := inFolder
		byKey.Group = nil
		chs := []channel.Channel{byKey, byKey}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				CreateMany(ctx, &chs, channel.RetrieveIfNameExists())
		})).To(MatchError(ContainSubstring(
			"duplicate channel name 'pt_01' in request",
		)))
	})

	It("Should create a channel whose key holds a channel of another name", func(
		ctx SpecContext,
	) {
		renamed := atTop
		renamed.Name = "pt_03"
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Create(ctx, &renamed, channel.RetrieveIfNameExists())
		})).To(Succeed())
		Expect(renamed.Key()).ToNot(Equal(atTop.Key()))
		Expect(renamed.Name).To(Equal("pt_03"))
	})
})

var _ = Describe("Path", func() {
	stand := group.Group{Key: uuid.New(), Name: "stand"}
	sensors := group.Group{Key: uuid.New(), Name: "sensors"}
	refused := func(id resource.ID) bool { return id != sensors.ResourceID() }

	DescribeTable("Should report whether a subject can see each folder of a path",
		func(p channel.Path, visible bool) {
			Expect(p.Visible(refused)).To(Equal(visible))
		},
		Entry(
			"through folders that the subject can see",
			channel.Path{Folders: group.Path{stand}, Name: "pt"},
			true,
		),
		Entry(
			"through a folder that the subject cannot see",
			channel.Path{Folders: group.Path{stand, sensors}, Name: "pt"},
			false,
		),
		Entry("at the top level", channel.Path{Name: "pt"}, true),
	)
})
