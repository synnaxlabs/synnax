// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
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
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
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
		x                 fixture
		stand, sensors    string
		standKey          *group.Key
		root, top, nested channel.Channel
	)
	create := func(
		ctx SpecContext,
		tx gorp.Tx,
		name string,
		g *group.Key,
	) channel.Key {
		GinkgoHelper()
		ch := virtualIn(name, g)
		Expect(x.svc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
		return ch.Key()
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		stand, sensors = UniqueChannelName(), UniqueChannelName()
		standKey = x.folder(ctx, stand, nil)
		root = x.createIn(ctx, UniqueChannelName(), nil)
		top = x.createIn(ctx, UniqueChannelName(), standKey)
		nested = x.createIn(
			ctx, UniqueChannelName(), x.folder(ctx, sensors, standKey),
		)
	})

	Describe("VacantPlace", func() {
		It("Should return the folder and the name of a path that nothing holds", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			at, ok := MustSucceed2(x.svc.VacantPlace(ctx, x.db, stand+"."+name))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Group: standKey, Handle: name}))
			at, ok = MustSucceed2(x.svc.VacantPlace(ctx, x.db, name))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Handle: name}))
		})

		It("Should keep the case of the handle", func(ctx SpecContext) {
			name := strings.ToUpper(UniqueChannelName())
			at, ok := MustSucceed2(x.svc.VacantPlace(ctx, x.db, stand+"."+name))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Group: standKey, Handle: name}))
		})

		It("Should number a name that a channel or a folder holds", func(
			ctx SpecContext,
		) {
			tx := DeferClose(x.db.OpenTx())
			held := UniqueChannelName()
			create(ctx, tx, held, standKey)
			at, ok := MustSucceed2(x.svc.VacantPlace(ctx, tx, stand+"."+held))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Group: standKey, Handle: held + "_2"}))
			at, ok = MustSucceed2(x.svc.VacantPlace(ctx, tx, stand))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Handle: stand + "_2"}))
		})

		It("Should number a Global name past each project that holds it", func(
			ctx SpecContext,
		) {
			tx := DeferClose(x.db.OpenTx())
			held := UniqueChannelName()
			for _, name := range []string{held, held + "_2"} {
				// The projects do not exist, so the spec stores each folder with no
				// check.
				Expect(gorp.WrapWriter[group.Key, *group.Group](tx).Set(
					ctx,
					&group.Group{
						Key:    uuid.New(),
						Name:   name,
						Handle: name,
						Scope:  resource.TypeChannel,
						Parent: &resource.ID{
							Type: resource.TypeProject, Key: uuid.New().String(),
						},
					},
				)).To(Succeed())
			}
			at, ok := MustSucceed2(x.svc.VacantPlace(ctx, tx, held))
			Expect(ok).To(BeTrue())
			Expect(at).To(Equal(channel.Place{Handle: held + "_3"}))
		})

		DescribeTable("Should return false when a folder on the path does not exist",
			func(ctx SpecContext, path string) {
				at, ok := MustSucceed2(x.svc.VacantPlace(ctx, x.db, path))
				Expect(ok).To(BeFalse())
				Expect(at).To(BeZero())
			},
			Entry("with a valid name", "no_folder.clock"),
			Entry("with a name that a new folder cannot have", "no\tfolder.clock"),
			Entry("with no name", "no_folder..clock"),
		)
	})

	Describe("PlaceAt", func() {
		missing := func(h handle.Handle, name string) group.Group {
			return group.Group{Handle: h, Name: name, Scope: resource.TypeChannel}
		}
		at := func(ctx SpecContext, path string) channel.Place {
			GinkgoHelper()
			return MustSucceed(x.svc.PlaceAt(ctx, x.db, uuid.Nil(), path))
		}

		It("Should return the deepest folder and the folders that are missing", func(
			ctx SpecContext,
		) {
			Expect(at(ctx, "pt_1")).To(Equal(channel.Place{Handle: "pt_1"}))
			Expect(at(ctx, stand+".pt_1")).
				To(Equal(channel.Place{Group: standKey, Handle: "pt_1"}))
			Expect(at(ctx, stand+".fuel.tank.pt_1")).To(Equal(channel.Place{
				Group: standKey,
				Missing: []group.Group{
					missing("fuel", "fuel"), missing("tank", "tank"),
				},
				Handle: "pt_1",
			}))
			Expect(at(ctx, "no_folder.pt_1")).To(Equal(channel.Place{
				Missing: []group.Group{missing("no_folder", "no_folder")},
				Handle:  "pt_1",
			}))
			Expect(at(ctx, stand+".")).To(Equal(channel.Place{Group: standKey}))
		})

		It("Should make the handle of the channel from the last name", func(
			ctx SpecContext,
		) {
			Expect(at(ctx, stand+".Pressure (bar)")).
				To(Equal(channel.Place{Group: standKey, Handle: "pressure_bar"}))
		})

		It("Should find a folder by its handle in another case", func(ctx SpecContext) {
			Expect(at(ctx, strings.ToUpper(stand)+".pt_1")).
				To(Equal(channel.Place{Group: standKey, Handle: "pt_1"}))
		})

		It("Should find a folder by the handle that its text gives", func(
			ctx SpecContext,
		) {
			Expect(at(ctx, strings.ReplaceAll(stand, "_", " ")+".pt_1")).
				To(Equal(channel.Place{Group: standKey, Handle: "pt_1"}))
		})

		It("Should prefer the folder that has the text itself as its handle", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			made := MustSucceed(x.tryHandle(ctx, name, nil))
			Expect(at(ctx, "_"+name+".pt_1")).
				To(Equal(channel.Place{Group: &made.Key, Handle: "pt_1"}))
			own := MustSucceed(x.tryHandle(ctx, "_"+name, nil))
			Expect(at(ctx, strings.ToUpper("_"+name)+".pt_1")).
				To(Equal(channel.Place{Group: &own.Key, Handle: "pt_1"}))
		})

		It("Should find a folder whose handle has no letter or digit", func(
			ctx SpecContext,
		) {
			g := MustSucceed(x.tryHandle(ctx, "__", standKey))
			Expect(at(ctx, stand+".__.pt_1")).
				To(Equal(channel.Place{Group: &g.Key, Handle: "pt_1"}))
		})

		It("Should give a missing folder a handle and keep its name", func(
			ctx SpecContext,
		) {
			Expect(at(ctx, stand+".Fuel tank.pt_1")).To(Equal(channel.Place{
				Group:   standKey,
				Missing: []group.Group{missing("fuel_tank", "Fuel tank")},
				Handle:  "pt_1",
			}))
		})

		DescribeTable("Should refuse a folder that no channel can go in",
			func(ctx SpecContext, path, message string) {
				Expect(
					x.svc.PlaceAt(ctx, x.db, uuid.Nil(), path),
				).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
			},
			Entry("no name", "a..pt_1", "a folder in 'a..pt_1' has no name"),
			Entry("no name at the top", ".pt_1", "a folder in '.pt_1' has no name"),
			Entry("no letter or digit", "a.!!!.pt_1", "has no letter or digit"),
		)

		It("Should find a global folder for a project", func(ctx SpecContext) {
			Expect(x.svc.PlaceAt(ctx, x.db, uuid.New(), stand+".pt_1")).
				To(Equal(channel.Place{Group: standKey, Handle: "pt_1"}))
		})
	})

	Describe("MakeFolders", func() {
		It("Should return a folder that exists, and nil for no folder", func(
			ctx SpecContext,
		) {
			tx := DeferClose(x.db.OpenTx())
			Expect(x.svc.NewWriter(tx).MakeFolders(ctx, uuid.Nil(), stand+".pt_1")).
				To(Equal(standKey))
			Expect(x.svc.NewWriter(tx).MakeFolders(ctx, uuid.Nil(), "pt_1")).To(BeNil())
		})

		It("Should make the folders that are missing once", func(ctx SpecContext) {
			tx := DeferClose(x.db.OpenTx())
			path := stand + "." + UniqueChannelName() + ".tank.pt_1"
			made := MustSucceed(x.svc.NewWriter(tx).MakeFolders(ctx, uuid.Nil(), path))
			Expect(x.svc.PlaceAt(ctx, tx, uuid.Nil(), path)).
				To(Equal(channel.Place{Group: made, Handle: "pt_1"}))
			Expect(
				x.svc.NewWriter(tx).MakeFolders(ctx, uuid.Nil(), path),
			).To(Equal(made))
		})

		It("Should find the folder that it made by the same name again", func(
			ctx SpecContext,
		) {
			tx := DeferClose(x.db.OpenTx())
			w := x.svc.NewWriter(tx)
			name := "Tank " + UniqueChannelName()
			made := MustSucceed(w.MakeFolders(ctx, uuid.Nil(), name+".pt_1"))
			Expect(w.MakeFolders(ctx, uuid.Nil(), name+".pt_2")).To(Equal(made))
			Expect(w.MakeFolders(ctx, uuid.Nil(), strings.ToUpper(name)+".pt_2")).
				To(Equal(made))
		})

		It("Should make the first folder at the top of the unit", func(
			ctx SpecContext,
		) {
			projects := MustOpen(project.OpenService(
				ctx, project.ServiceConfig{DB: x.db},
			))
			tx := DeferClose(x.db.OpenTx())
			p := project.Project{Name: UniqueChannelName()}
			Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
			parentOf := func(unit uuid.UUID) *resource.ID {
				GinkgoHelper()
				made := MustSucceed(x.svc.NewWriter(tx).MakeFolders(
					ctx, unit, UniqueChannelName()+".pt_1",
				))
				var g group.Group
				Expect(x.groups.NewRetrieve().
					Where(group.MatchKeys(*made)).
					Entry(&g).
					Exec(ctx, tx)).To(Succeed())
				return g.Parent
			}
			Expect(parentOf(uuid.Nil())).To(BeNil())
			Expect(parentOf(p.Key)).To(HaveValue(Equal(p.ResourceID())))
		})

		DescribeTable("Should refuse a folder that it cannot make",
			func(ctx SpecContext, name func() string, message string) {
				tx := DeferClose(x.db.OpenTx())
				Expect(x.svc.NewWriter(tx).MakeFolders(
					ctx, uuid.Nil(), stand+"."+name()+".pt_1",
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("with the name of a channel",
				func() string { return top.Handle }, "already exists"),
			Entry("with no name", func() string { return "" }, "has no name"),
		)
	})

	Describe("FreeName", func() {
		It("Should return a name that nothing holds", func(ctx SpecContext) {
			name := UniqueChannelName()
			for _, g := range []*group.Key{nil, standKey} {
				Expect(x.svc.FreeHandle(
					ctx, x.db, nil, channel.Place{Group: g, Handle: name}, nil,
				)).To(Equal(name))
			}
		})

		It("Should number a name that a channel or a folder holds", func(
			ctx SpecContext,
		) {
			Expect(x.svc.FreeHandle(
				ctx, x.db, nil, channel.Place{Group: standKey, Handle: top.Handle}, nil,
			)).To(Equal(top.Handle + "_2"))
			Expect(x.svc.FreeHandle(
				ctx, x.db, nil, channel.Place{Handle: stand}, nil,
			)).To(Equal(stand + "_2"))
		})

		It("Should step over only the promised handles in a folder that is missing",
			func(ctx SpecContext) {
				at := channel.Place{
					Missing: []group.Group{{Handle: "fuel"}}, Handle: top.Handle,
				}
				Expect(x.svc.FreeHandle(ctx, x.db, nil, at, nil)).To(Equal(top.Handle))
				Expect(x.svc.FreeHandle(
					ctx, x.db, nil, at, set.New(top.Handle, top.Handle+"_2"),
				)).To(Equal(top.Handle + "_3"))
			},
		)

		It("Should step over the promised names", func(ctx SpecContext) {
			name := UniqueChannelName()
			promised := set.New(name, name+"_2", top.Handle+"_2")
			Expect(x.svc.FreeHandle(
				ctx, x.db, nil, channel.Place{Handle: name}, promised,
			)).To(Equal(name + "_3"))
			Expect(x.svc.FreeHandle(
				ctx,
				x.db,
				nil,
				channel.Place{Group: standKey, Handle: top.Handle},
				promised,
			)).To(Equal(top.Handle + "_3"))
		})
	})

	It("Should find a channel at the top by its name alone", func(ctx SpecContext) {
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths(root.Handle))).
			To(ConsistOf(root.Key()))
	})

	It(
		"Should find a channel in nested folders by its full path",
		func(ctx SpecContext) {
			Expect(x.keysAt(ctx, x.db, channel.MatchPaths(
				stand+"."+top.Handle,
				stand+"."+sensors+"."+nested.Handle,
			))).To(ConsistOf(top.Key(), nested.Key()))
		},
	)

	It("Should read a path that holds only digits as a handle, and not as a key", func(
		ctx SpecContext,
	) {
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths(
			root.Key().String(),
			nested.Key().String(),
			stand+"."+top.Handle,
		))).To(ConsistOf(top.Key()))
	})

	It("Should match no channel in a folder by its name alone", func(ctx SpecContext) {
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths(top.Handle))).To(BeEmpty())
	})

	It("Should match no channel by a path that skips a folder", func(ctx SpecContext) {
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths(sensors+"."+nested.Handle))).
			To(BeEmpty())
	})

	It("Should match nothing at a folder, under a channel, or at no record", func(
		ctx SpecContext,
	) {
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths(
			stand,
			stand+"."+sensors,
			root.Handle+".x",
			stand+".missing",
			"",
		))).To(BeEmpty())
	})

	Describe("MatchSiblings", func() {
		It("Should match a channel at the top by its name", func(ctx SpecContext) {
			Expect(x.keysAt(ctx, x.db, channel.MatchSiblings(
				group.Sibling{Name: root.Handle},
			))).To(ConsistOf(root.Key()))
		})

		It("Should match a channel in a folder by the folder and its name", func(
			ctx SpecContext,
		) {
			Expect(x.keysAt(ctx, x.db, channel.MatchSiblings(
				group.Sibling{Parent: *standKey, Name: top.Handle},
			))).To(ConsistOf(top.Key()))
		})

		It("Should match no channel of the name in another folder", func(
			ctx SpecContext,
		) {
			Expect(x.keysAt(ctx, x.db, channel.MatchSiblings(
				group.Sibling{Parent: *standKey, Name: root.Handle},
				group.Sibling{Name: top.Handle},
			))).To(BeEmpty())
		})
	})

	It("Should delete by name only the channel of the name that is not in a folder",
		func(ctx SpecContext) {
			name := UniqueChannelName()
			atTop := x.createIn(ctx, name, nil)
			inStand := x.createIn(ctx, name, standKey)
			places := channel.MatchSiblings(
				group.Sibling{Name: name},
				group.Sibling{Parent: *standKey, Name: name},
			)
			Expect(x.keysAt(ctx, x.db, places)).
				To(ConsistOf(atTop.Key(), inStand.Key()))
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.DeleteManyByHandles(ctx, []string{name}, false)
			})).To(Succeed())
			Expect(x.keysAt(ctx, x.db, places)).To(ConsistOf(inStand.Key()))
		},
	)

	It("Should find a channel and a folder that its transaction staged", func(
		ctx SpecContext,
	) {
		name, dir := UniqueChannelName(), UniqueChannelName()
		tx := DeferClose(x.db.OpenTx())
		k := create(ctx, tx, name, new(createFolder(ctx, tx, x.groups, dir, nil)))
		Expect(x.keysAt(ctx, tx, channel.MatchPaths(dir+"."+name))).To(ConsistOf(k))
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths(dir+"."+name))).To(BeEmpty())
	})

	It("Should match the eq and in of the path line of a Where", func(ctx SpecContext) {
		topPath := stand + "." + top.Handle
		eq := MustSucceed(channel.MatchWhere(channel.Where{
			Path: &filter.Set[string]{Eq: &topPath},
		}))
		Expect(x.keysAt(ctx, x.db, eq)).To(ConsistOf(top.Key()))
		in := MustSucceed(channel.MatchWhere(channel.Where{
			Path: &filter.Set[string]{In: []string{topPath, root.Handle}},
		}))
		Expect(x.keysAt(ctx, x.db, in)).To(ConsistOf(top.Key(), root.Key()))
		Expect(channel.MatchWhere(channel.Where{Path: &filter.Set[string]{}})).
			Error().To(MatchError(ContainSubstring("path")))
	})

	DescribeTable("Should match no channel through a folder that Allow refuses",
		func(
			ctx SpecContext,
			at func(allowed func(resource.ID) bool, f channel.Filter) channel.Retrieve,
		) {
			keysAt := func(allowed func(resource.ID) bool, path string) []channel.Key {
				GinkgoHelper()
				var chs []channel.Channel
				Expect(at(allowed, channel.MatchPaths(path)).
					Entries(&chs).
					Exec(ctx, x.db)).To(Succeed())
				return channel.KeysFromChannels(chs)
			}
			hidden := func(id resource.ID) bool { return id != group.ResourceID(*standKey) }
			all := func(resource.ID) bool { return true }
			topPath := stand + "." + top.Handle
			Expect(keysAt(hidden, topPath)).To(BeEmpty())
			Expect(keysAt(hidden, stand+"."+sensors+"."+nested.Handle)).To(BeEmpty())
			Expect(keysAt(hidden, root.Handle)).To(ConsistOf(root.Key()))
			Expect(keysAt(all, topPath)).To(ConsistOf(top.Key()))
		},
		Entry("before Where", func(
			allowed func(resource.ID) bool, f channel.Filter,
		) channel.Retrieve {
			return x.svc.NewRetrieve().Allow(allowed).Where(f)
		}),
		Entry("after Where", func(
			allowed func(resource.ID) bool, f channel.Filter,
		) channel.Retrieve {
			return x.svc.NewRetrieve().Where(f).Allow(allowed)
		}),
	)

	It("Should return the folders and the name of each channel", func(
		ctx SpecContext,
	) {
		chs := []channel.Channel{nested, root, top}
		Expect(channel.PathTexts(MustSucceed(channel.Paths(ctx, x.db, chs)))).
			To(Equal([]string{
				stand + "." + sensors + "." + nested.Handle,
				root.Handle,
				stand + "." + top.Handle,
			}))
		Expect(channel.Paths(ctx, x.db, nil)).To(BeEmpty())
	})

	It("Should join the names of the folders and the channel of each path", func() {
		folders := group.Path{{Handle: "stand"}, {Handle: "sensors"}}
		Expect(channel.PathTexts([]channel.Path{
			{Folders: folders, Handle: "pt_01"},
			{Handle: "at_top"},
			{Folders: folders[:1], Handle: "pt_02"},
		})).To(Equal([]string{"stand.sensors.pt_01", "at_top", "stand.pt_02"}))
		Expect(channel.PathTexts(nil)).To(BeEmpty())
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
			want := c.Path + suffix
			var parent *group.Key
			if len(c.Folders) > 0 {
				want = top + "." + want
				parent = x.folder(ctx, top, nil)
				for _, name := range c.Folders {
					parent = x.folder(ctx, name, parent)
				}
			}
			ch := x.stored(ctx, x.createIn(ctx, c.Channel+suffix, parent).Key())
			paths := MustSucceed(channel.Paths(ctx, x.db, []channel.Channel{ch}))
			Expect(channel.PathTexts(paths)).To(Equal([]string{want}))
		},
		lo.Map(vectors.Cases, func(c pathCase, i int) TableEntry {
			return Entry(c.Name, i, c)
		}),
	)

	Describe("KeysByPaths", Ordered, func() {
		var (
			hidden                   *group.Key
			name, hiddenName         string
			atTop, inStand, inHidden channel.Channel
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			name, hiddenName = UniqueChannelName(), UniqueChannelName()
			hidden = x.folder(ctx, hiddenName, nil)
			atTop = x.createIn(ctx, name, nil)
			inStand = x.createIn(ctx, name, standKey)
			inHidden = x.createIn(ctx, name, hidden)
		})
		allowed := func(id resource.ID) bool { return id != group.ResourceID(*hidden) }

		It("Should look up a name at the top level and a path, in order",
			func(ctx SpecContext) {
				Expect(x.svc.KeysByPaths(ctx, x.db, allowed, nil, []string{
					name,
					stand + "." + name,
				})).To(Equal(channel.Keys{atTop.Key(), inStand.Key()}))
			})

		It("Should name the paths of the name that the subject can see when a path is "+
			"missing", func(ctx SpecContext) {
			missing := []string{"rig." + name}
			shown := []string{name, stand + "." + name}
			slices.Sort(shown)
			Expect(x.svc.KeysByPaths(ctx, x.db, allowed, nil, missing)).Error().
				To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(fmt.Sprintf(
						"channel %s does not exist. Did you mean %s?",
						missing[0],
						strings.Join(shown, ", "),
					)),
				))
		})

		It(
			"Should treat a channel behind a folder that the subject cannot see as missing",
			func(ctx SpecContext) {
				paths := []string{hiddenName + "." + name}
				Expect(x.svc.KeysByPaths(ctx, x.db, allowed, nil, paths)).Error().
					To(MatchError(query.ErrNotFound))
				Expect(x.svc.KeysByPaths(ctx, x.db, nil, nil, paths)).
					To(Equal(channel.Keys{inHidden.Key()}))
			},
		)

		It(
			"Should read a string of digits as a path, and not as the key of a live channel",
			func(ctx SpecContext) {
				digits := atTop.Key().String()
				paths := []string{digits}
				Expect(x.svc.KeysByPaths(ctx, x.db, nil, nil, paths)).Error().
					To(MatchError("channel " + digits + " does not exist"))
				named := x.createIn(ctx, UniqueChannelName(), nil)
				storeHandle(ctx, x.db, x.svc, named.Key(), digits)
				Expect(x.svc.KeysByPaths(ctx, x.db, nil, nil, paths)).
					To(Equal(channel.Keys{named.Key()}))
			},
		)
	})
})

var _ = Describe("Path reads", func() {
	DescribeTable("Should read no channel record for a line with an empty in",
		func(ctx SpecContext, w channel.Where) {
			x := openFixture(ctx)
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			corrupt[channel.Channel](ctx, x.db, ch.Key())
			none := MustSucceed(channel.MatchWhere(w))
			Expect(x.keysAt(ctx, x.db, none)).To(BeEmpty())
		},
		Entry("of names", channel.Where{Handle: &filter.String{In: []string{}}}),
		Entry("of keys", channel.Where{
			Key: &filter.Set[channel.Key]{In: []channel.Key{}},
		}),
		Entry("of paths", channel.Where{
			Path: &filter.Set[string]{In: []string{}},
		}),
	)
})

// namesake returns a virtual channel named pt_01 with localKey in the folder g.
func namesake(localKey channel.LocalKey, g *group.Key) channel.Channel {
	ch := virtualIn("pt_01", g)
	ch.RawKey = distchannel.NewKey(node.KeyFree, localKey)
	return ch
}

// namesakes is a fixture over two stored channels named pt_01: atTop, and inFolder in
// the folder "stand", which has the higher key.
type namesakes struct {
	fixture
	atTop, inFolder channel.Channel
}

func openNamesakes(ctx SpecContext) namesakes {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	cfg, groups := serviceConfig(ctx, node, node.DB)
	x := namesakes{db: node.DB, groups: groups}
	x.atTop, x.inFolder = namesake(7, nil), namesake(8, x.folder(ctx, "stand", nil))
	createStored(ctx, x.db, x.atTop, x.inFolder)
	x.svc = MustOpen(channel.OpenService(ctx, cfg))
	return x
}

// rewrite returns a calculation that reads pt_01, rewritten with renames.
func rewrite(ctx SpecContext, renames *channelv1.Renames) string {
	GinkgoHelper()
	w := channelv1.Rewriter{Renames: renames, Ambient: stl.NewSymbols()}
	return MustSucceed(w.Rewrite(ctx, channelv1.Source{
		Text: "return pt_01 * 2",
		Form: channelv1.FormCalculation,
	})).Text
}

var _ = Describe("Stored namesakes", func() {
	var x namesakes
	BeforeEach(func(ctx SpecContext) { x = openNamesakes(ctx) })

	It("Should find the top channel by its name and the other by its path", func(
		ctx SpecContext,
	) {
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths("pt_01"))).
			To(ConsistOf(x.atTop.Key()))
		Expect(x.keysAt(ctx, x.db, channel.MatchPaths("stand.pt_01"))).
			To(ConsistOf(x.inFolder.Key()))
	})

	Describe("PathRename", func() {
		It(
			"Should bind a name to the channel with the highest key and read its path",
			func(
				ctx SpecContext,
			) {
				renames := MustSucceed(channel.PathRename(
					ctx,
					x.db,
					[]channel.Channel{x.atTop, x.inFolder},
				))
				Expect(MustBeOK(renames.Bound("pt_01"))).To(Equal(x.inFolder.Key()))
				Expect(
					MustBeOK(renames.Path(x.inFolder.Key())),
				).To(Equal("stand.pt_01"))
				_, folded := renames.Path(x.atTop.Key())
				Expect(folded).To(BeFalse())
				Expect(rewrite(ctx, renames)).To(Equal("return stand.pt_01 * 2"))
			},
		)
	})

	Describe("Create", func() {
		It(
			"Should retrieve a channel by its key before the namesake in its folder",
			func(
				ctx SpecContext,
			) {
				retrieveOrCreate := func(ch channel.Channel) channel.Key {
					GinkgoHelper()
					Expect(
						x.create(ctx, &ch, channel.RetrieveIfExists()),
					).To(Succeed())
					return ch.Key()
				}
				Expect(retrieveOrCreate(x.atTop)).To(Equal(x.atTop.Key()))
				byKey := x.inFolder
				byKey.Group = nil
				Expect(retrieveOrCreate(byKey)).To(Equal(x.inFolder.Key()))
				byName := byKey
				byName.RawKey = channel.FreeKey
				Expect(retrieveOrCreate(byName)).To(Equal(x.atTop.Key()))
			},
		)

		It("Should retrieve a channel by its key and the namesake at its place in one "+
			"create", func(ctx SpecContext) {
			byKey := x.inFolder
			byKey.Group = nil
			byName := byKey
			byName.RawKey = channel.FreeKey
			chs := []channel.Channel{byKey, byName}
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.CreateMany(ctx, &chs, channel.RetrieveIfExists())
			})).To(Succeed())
			Expect(channel.KeysFromChannels(chs)).
				To(Equal(channel.Keys{x.inFolder.Key(), x.atTop.Key()}))
		})

		It(
			"Should refuse a create that names one stored channel twice by its key",
			func(
				ctx SpecContext,
			) {
				byKey := x.inFolder
				byKey.Group = nil
				chs := []channel.Channel{byKey, byKey}
				Expect(x.write(ctx, func(w channel.Writer) error {
					return w.CreateMany(ctx, &chs, channel.RetrieveIfExists())
				})).To(MatchError(ContainSubstring(
					"duplicate channel handle pt_01 in request",
				)))
			},
		)

		It("Should create a channel whose key holds a channel of another name", func(
			ctx SpecContext,
		) {
			renamed := x.atTop
			renamed.Handle = "pt_03"
			Expect(
				x.create(ctx, &renamed, channel.RetrieveIfExists()),
			).To(Succeed())
			Expect(renamed.Key()).ToNot(Equal(x.atTop.Key()))
			Expect(renamed.Handle).To(Equal("pt_03"))
		})
	})
})

var _ = Describe("ImportText", func() {
	DescribeTable("Should return the names by which an old file reads a channel",
		func(name, oldName string) {
			c := channel.Channel{Handle: "pt_01", Name: name, DataType: telem.Float32T}
			Expect(channel.ImportText(c)).To(Equal(channelv1.TextChannel{
				Name: "pt_01", OldName: oldName, DataType: telem.Float32T,
			}))
		},
		Entry("with no name", "", ""),
		Entry("with the old name that the upgrade kept", "pt-01", "pt-01"),
		Entry("with a name that an old file reads by no text", "PT 01 - outlet", ""),
		Entry("with a name that is a handle", "tank_pt", ""),
	)
})

var _ = Describe("ImportRename", func() {
	var (
		x            fixture
		stand, plant *group.Key
	)
	BeforeEach(func(ctx SpecContext) {
		x = openFixture(ctx)
		stand, plant = x.folder(ctx, "stand", nil), x.folder(ctx, "plant", nil)
	})
	// store stores a channel named pt_01 past the writer.
	store := func(
		ctx SpecContext,
		localKey channel.LocalKey,
		g *group.Key,
	) channel.Channel {
		GinkgoHelper()
		ch := namesake(localKey, g)
		createStored(ctx, x.db, ch)
		return ch
	}

	It("Should write the path of the one channel that holds a name", func(
		ctx SpecContext,
	) {
		inFolder := store(ctx, 7, stand)
		renames := MustSucceed(channel.ImportRename(
			ctx,
			x.db,
			[]channel.Channel{inFolder},
		))
		Expect(MustBeOK(renames.Bound("pt_01"))).To(Equal(inFolder.Key()))
		Expect(rewrite(ctx, renames)).To(Equal("return stand.pt_01 * 2"))
	})

	It("Should write the path of a channel for its old name and for its handle", func(
		ctx SpecContext,
	) {
		ch := namesake(7, stand)
		ch.Name = "pt-01"
		createStored(ctx, x.db, ch)
		renames := MustSucceed(channel.ImportRename(ctx, x.db, []channel.Channel{ch}))
		Expect(MustBeOK(renames.Bound("pt-01"))).To(Equal(ch.Key()))
		Expect(rewrite(ctx, renames)).To(Equal("return stand.pt_01 * 2"))
	})

	It("Should bind the top-level channel of a name that a channel with a higher key "+
		"in a folder also holds, and keep the name", func(ctx SpecContext) {
		atTop, inFolder := store(ctx, 7, nil), store(ctx, 8, stand)
		renames := MustSucceed(channel.ImportRename(
			ctx,
			x.db,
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
		inStand, inPlant := store(ctx, 7, stand), store(ctx, 8, plant)
		renames := MustSucceed(channel.ImportRename(
			ctx,
			x.db,
			[]channel.Channel{inStand, inPlant},
		))
		key := MustBeOK(renames.Bound("pt_01"))
		Expect(key).To(BeElementOf(inStand.Key(), inPlant.Key()))
		_, folded := renames.Path(key)
		Expect(folded).To(BeFalse())
		Expect(rewrite(ctx, renames)).To(Equal("return pt_01 * 2"))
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
			channel.Path{Folders: group.Path{stand}, Handle: "pt"},
			true,
		),
		Entry(
			"through a folder that the subject cannot see",
			channel.Path{Folders: group.Path{stand, sensors}, Handle: "pt"},
			false,
		),
		Entry("at the top level", channel.Path{Handle: "pt"}, true),
	)
})
