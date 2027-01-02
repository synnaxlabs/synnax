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
	"context"
	"encoding/json/v2"
	"io"
	"slices"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	v0 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/unicode/norm"
)

// newNode opens a node of a new Core.
func newNode(ctx context.Context) testutil.Node { return testutil.NewNode(ctx) }

// linkHolder holds channel keys in each of the places that an exported file holds them:
// a field, a list, a map value, and a field of a frozen version.
type linkHolder struct {
	Channel channel.Key            `json:"channel"`
	List    []channel.Key          `json:"list,omitzero"`
	Map     map[string]channel.Key `json:"map,omitzero"`
	Frozen  v0.Key                 `json:"frozen,omitzero"`
}

var _ = Describe("Links", Ordered, func() {
	var (
		db         *gorp.DB
		groupSvc   *group.Service
		svc        *channel.Service
		stand      string
		sensors    string
		secret     group.Key
		hush       string
		accented   channel.Channel
		readable   func(resource.ID) bool
		root       channel.Channel
		top        channel.Channel
		nested     channel.Channel
		beside     channel.Channel
		twin       channel.Channel
		hidden     channel.Channel
		inSecret   channel.Channel
		alsoSecret channel.Channel
		deleted    channel.Key
	)
	create := func(tx gorp.Tx, ctx SpecContext, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
		return ch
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
			standKey := createFolder(ctx, tx, groupSvc, stand, nil)
			sensorsKey := createFolder(ctx, tx, groupSvc, sensors, &standKey)
			hush = UniqueChannelName()
			secret = createFolder(ctx, tx, groupSvc, hush, &standKey)
			accented = create(
				tx,
				ctx,
				new(createFolder(ctx, tx, groupSvc, "Caf\u00e9", nil)),
			)
			root = create(tx, ctx, nil)
			top = create(tx, ctx, &standKey)
			nested = create(tx, ctx, &sensorsKey)
			beside = create(tx, ctx, &sensorsKey)
			twin = create(tx, ctx, new(createFolder(ctx, tx, groupSvc, sensors, nil)))
			hidden = create(tx, ctx, nil)
			inSecret = create(tx, ctx, &secret)
			alsoSecret = create(tx, ctx, &secret)
			deleted = create(tx, ctx, nil).Key()
			return nil
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, deleted, false)
		})).To(Succeed())
		readable = func(id resource.ID) bool {
			return id != hidden.ResourceID() && id != group.ResourceID(secret)
		}
	})
	write := func(ctx SpecContext, v linkHolder) string {
		GinkgoHelper()
		return string(MustSucceed(json.Marshal(v, svc.LinkWriter(ctx, db, readable))))
	}

	Describe("LinkWriter", func() {
		It(
			"Should write a channel at the top level as its name",
			func(ctx SpecContext) {
				Expect(write(ctx, linkHolder{Channel: root.Key()})).
					To(MatchJSON(`{"channel": "` + root.Name + `"}`))
			},
		)

		It(
			"Should write a channel in folders as the folder names and its name, joined "+
				"by '.'",
			func(ctx SpecContext) {
				Expect(write(ctx, linkHolder{
					Channel: top.Key(),
					List:    []channel.Key{nested.Key()},
				})).To(MatchJSON(`{
				"channel": "` + stand + "." + top.Name + `",
				"list": ["` + stand + "." + sensors + "." + nested.Name + `"]
			}`))
			},
		)

		It("Should write each key in a list, a map value, and a frozen version", func(
			ctx SpecContext,
		) {
			Expect(write(ctx, linkHolder{
				List:   []channel.Key{root.Key(), top.Key()},
				Map:    map[string]channel.Key{"a": root.Key()},
				Frozen: root.Key(),
			})).To(MatchJSON(`{
				"channel": 0,
				"list": ["` + root.Name + `", "` + stand + "." + top.Name + `"],
				"map": {"a": "` + root.Name + `"},
				"frozen": "` + root.Name + `"
			}`))
		})

		DescribeTable("Should write a key of no channel as 0", func(
			ctx SpecContext,
			key func() channel.Key,
		) {
			Expect(write(ctx, linkHolder{Channel: key()})).
				To(MatchJSON(`{"channel": 0}`))
		},
			Entry("the zero key", func() channel.Key { return 0 }),
			Entry("a deleted channel", func() channel.Key { return deleted }),
			Entry("a key never issued", func() channel.Key { return 4_000_000 }),
		)

		DescribeTable("Should write the raw key of a channel the exporter cannot "+
			"retrieve", func(ctx SpecContext, ch func() channel.Channel) {
			Expect(write(ctx, linkHolder{Channel: ch().Key()})).
				To(MatchJSON(`{"channel": ` + ch().Key().String() + `}`))
		},
			Entry("a hidden channel", func() channel.Channel { return hidden }),
			Entry("a channel in a hidden folder", func() channel.Channel {
				return inSecret
			}),
		)

		It("Should write every channel when readable is nil", func(ctx SpecContext) {
			Expect(json.Marshal(
				linkHolder{Channel: hidden.Key()},
				svc.LinkWriter(ctx, db, nil),
			)).To(MatchJSON(`{"channel": "` + hidden.Name + `"}`))
		})

		It("Should write each path as the snapshot holds it", func(ctx SpecContext) {
			tx := db.OpenTx()
			DeferClose(tx)
			renamed := UniqueChannelName()
			Expect(svc.NewWriter(tx).Rename(ctx, root.Key(), renamed, false)).
				To(Succeed())
			Expect(json.Marshal(
				linkHolder{Channel: root.Key()},
				svc.LinkWriter(ctx, tx, readable),
			)).To(MatchJSON(`{"channel": "` + renamed + `"}`))
			Expect(write(ctx, linkHolder{Channel: root.Key()})).
				To(MatchJSON(`{"channel": "` + root.Name + `"}`))
		})
	})

	Describe("LinkPaths", func() {
		It(
			"Should give the path that LinkWriter writes, or empty for a raw key",
			func(ctx SpecContext) {
				Expect(svc.LinkPaths(
					ctx,
					db,
					readable,
					0,
					root.Key(),
					nested.Key(),
					hidden.Key(),
					inSecret.Key(),
					deleted,
					4_000_000,
				)).To(Equal(map[channel.Key]string{
					root.Key():     root.Name,
					nested.Key():   stand + "." + sensors + "." + nested.Name,
					hidden.Key():   "",
					inSecret.Key(): "",
				}))
			},
		)

		It("Should give every path when readable is nil", func(ctx SpecContext) {
			Expect(svc.LinkPaths(ctx, db, nil, hidden.Key(), inSecret.Key())).
				To(Equal(map[channel.Key]string{
					hidden.Key():   hidden.Name,
					inSecret.Key(): stand + "." + hush + "." + inSecret.Name,
				}))
		})
	})

	Describe("LinkReader", func() {
		read := func(r *channel.LinkReader, data string) linkHolder {
			GinkgoHelper()
			var v linkHolder
			Expect(json.Unmarshal([]byte(data), &v, r.Options())).To(Succeed())
			return v
		}
		reader := func(ctx SpecContext) *channel.LinkReader {
			GinkgoHelper()
			return svc.NewLinkReader(ctx, db, uuid.Nil(), readable)
		}

		It(
			"Should read a number as the raw key of a live channel",
			func(ctx SpecContext) {
				r := reader(ctx)
				Expect(read(r, `{"channel": `+hidden.Key().String()+`, "list": [`+
					root.Key().String()+`]}`)).To(Equal(linkHolder{
					Channel: hidden.Key(),
					List:    []channel.Key{root.Key()},
				}))
				Expect(r.Err()).To(Succeed())
			},
		)

		It(
			"Should read the raw key of no live channel as 0, a key never issued and a "+
				"deleted key alike",
			func(ctx SpecContext) {
				r := reader(ctx)
				Expect(read(r, `{"channel": 4000000, "list": [`+
					deleted.String()+`, `+root.Key().String()+`]}`)).To(Equal(linkHolder{
					List: []channel.Key{0, root.Key()},
				}))
				Expect(r.Err()).To(Succeed())
			},
		)

		It(
			"Should keep the raw key of no live channel that the subject cannot "+
				"retrieve",
			func(ctx SpecContext) {
				r := svc.NewLinkReader(ctx, db, uuid.Nil(), func(id resource.ID) bool {
					return id != channel.ResourceID(deleted) &&
						id != channel.ResourceID(4_000_000)
				})
				Expect(read(r, `{"channel": 4000000, "list": [`+
					deleted.String()+`, `+root.Key().String()+`]}`)).To(Equal(linkHolder{
					Channel: 4_000_000,
					List:    []channel.Key{deleted, root.Key()},
				}))
				Expect(
					r.TakeRawKeys(),
				).To(Equal(sorted(root.Key(), deleted, 4_000_000)))
			},
		)

		It(
			"Should keep the raw key of a retired clock, unless Drop has it",
			func(ctx SpecContext) {
				clocks := gorp.WrapWriter[channel.Key, *channel.RetiredClock](db)
				Expect(clocks.Set(ctx, &channel.RetiredClock{
					Key: deleted, Path: "daq_time", Users: channel.Keys{root.Key()},
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(clocks.Delete(ctx, deleted)).To(Succeed())
				})
				data := `{"list": [4000000, ` + deleted.String() + `]}`
				r := reader(ctx)
				Expect(read(r, data).List).To(Equal([]channel.Key{0, deleted}))
				r.Drop(deleted)
				Expect(read(r, data).List).To(Equal([]channel.Key{0, 0}))
			},
		)

		It("Should refuse a number that is not a channel key", func(ctx SpecContext) {
			var v linkHolder
			Expect(json.Unmarshal(
				[]byte(`{"channel": 1.5}`),
				&v,
				reader(ctx).Options(),
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("1.5 is not a channel key")),
			))
		})

		It(
			"Should list each key other than 0 read as a number since the last "+
				"TakeRawKeys, once and sorted",
			func(ctx SpecContext) {
				r := reader(ctx)
				read(r, `{"channel": `+top.Key().String()+`, "list": [0, `+
					deleted.String()+`, `+root.Key().String()+`, `+top.Key().String()+
					`], "map": {"a": "`+root.Name+`"}}`)
				read(r, `{"channel": `+root.Key().String()+`}`)
				Expect(r.TakeRawKeys()).To(Equal(
					sorted(root.Key(), top.Key(), deleted),
				))
				Expect(r.TakeRawKeys()).To(BeEmpty())
				read(r, `{"channel": `+root.Key().String()+`}`)
				Expect(r.TakeRawKeys()).To(Equal([]channel.Key{root.Key()}))
			},
		)

		DescribeTable(
			"Should keep a raw key after DropNew only when the Core had it in v0.62",
			func(
				ctx SpecContext,
				open func(context.Context) testutil.Node,
				free, dropped bool,
			) {
				node := open(ctx)
				cfg, _ := serviceConfig(ctx, node, node.DB)
				svc := MustOpen(channel.OpenService(ctx, cfg))
				ch := channel.Channel{
					Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true,
				}
				if free {
					ch.RawKey = distchannel.FreeKey
				}
				Expect(cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(ch.Key().Free()).To(Equal(free))
				r := svc.NewLinkReader(ctx, cfg.DB, uuid.Nil(), nil)
				r.DropNew()
				want := ch.Key()
				if dropped {
					want = 0
				}
				Expect(read(r, `{"channel": `+ch.Key().String()+`}`).Channel).
					To(Equal(want))
				Expect(r.Dropped(ch.Key())).To(Equal(dropped))
				Expect(r.TakeRawKeys()).To(Equal([]channel.Key{ch.Key()}))
				Expect(read(r, `{"channel": "`+ch.Name+`"}`).Channel).
					To(Equal(ch.Key()))
			},
			Entry("a channel of an upgraded Core",
				testutil.NewUpgradedNode, false, false),
			Entry("a free channel of an upgraded Core",
				testutil.NewUpgradedNode, true, false),
			Entry("a channel of a new Core", newNode, false, true),
			Entry("a free channel of a new Core", newNode, true, true),
		)

		It("Should read each raw key passed to Drop as 0", func(ctx SpecContext) {
			r := reader(ctx)
			r.Drop(root.Key())
			Expect(read(r, `{"channel": "`+root.Name+`", "list": [`+
				root.Key().String()+`, `+top.Key().String()+`]}`)).To(Equal(linkHolder{
				Channel: root.Key(),
				List:    []channel.Key{0, top.Key()},
			}))
			Expect(r.TakeRawKeys()).To(Equal(sorted(root.Key(), top.Key())))
		})

		It(
			"Should read a string as the exact path of a channel",
			func(ctx SpecContext) {
				r := reader(ctx)
				Expect(read(r, `{
				"channel": "`+root.Name+`",
				"list": ["`+stand+"."+top.Name+`"],
				"map": {"a": "`+stand+"."+sensors+"."+nested.Name+`"},
				"frozen": "`+root.Name+`"
			}`)).To(Equal(linkHolder{
					Channel: root.Key(),
					List:    []channel.Key{top.Key()},
					Map:     map[string]channel.Key{"a": nested.Key()},
					Frozen:  root.Key(),
				}))
				Expect(r.Err()).To(Succeed())
			},
		)

		It("Should read a path in any normal form", func(ctx SpecContext) {
			r := reader(ctx)
			path := norm.NFD.String("Caf\u00e9." + accented.Name)
			Expect(path).ToNot(Equal("Caf\u00e9." + accented.Name))
			Expect(read(r, `{"channel": "`+path+`"}`).Channel).
				To(Equal(accented.Key()))
			Expect(r.Err()).To(Succeed())
		})

		It("Should read a string of digits only as a path, not as a key",
			func(ctx SpecContext) {
				r := reader(ctx)
				Expect(read(r, `{"channel": "123"}`).Channel).To(BeZero())
				Expect(r.Err()).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(`no channel is at "123"`)),
				))
			})

		It("Should read null as no channel", func(ctx SpecContext) {
			r := reader(ctx)
			Expect(read(r, `{"channel": null}`).Channel).To(BeZero())
			Expect(r.Err()).To(Succeed())
		})

		It("Should list each path that matches no channel, quoted and sorted, once",
			func(ctx SpecContext) {
				r := reader(ctx)
				Expect(read(r, `{
					"channel": "Plant.pt_09",
					"list": ["Rig.tc_02", "`+root.Name+`", "Plant.pt_09"],
					"map": {"a": "`+top.Name+`"}
				}`)).To(Equal(linkHolder{
					List: []channel.Key{0, root.Key(), 0},
					Map:  map[string]channel.Key{"a": 0},
				}))
				Expect(r.Err()).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(`no channel is at "Plant.pt_09", `+
						`"Rig.tc_02", "`+top.Name+`"`)),
				))
			})

		It("Should list the paths of every file that one reader decodes",
			func(ctx SpecContext) {
				r := reader(ctx)
				read(r, `{"channel": "a.b"}`)
				read(r, `{"channel": "c.d"}`)
				Expect(r.Err()).To(MatchError(ContainSubstring(`"a.b", "c.d"`)))
			})

		It("Should list the paths of one file alone after TakeErr", func(
			ctx SpecContext,
		) {
			r := reader(ctx)
			read(r, `{"channel": "a.b"}`)
			Expect(r.TakeErr()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`no channel is at "a.b"`)),
			))
			Expect(r.TakeErr()).To(Succeed())
			read(r, `{"channel": "a.b", "list": ["c.d"]}`)
			Expect(r.TakeErr()).To(MatchError(ContainSubstring(
				`no channel is at "a.b", "c.d"`,
			)))
			read(r, `{"channel": "`+root.Name+`"}`)
			Expect(r.TakeErr()).To(Succeed())
		})

		It(
			"Should read the path of a hidden channel as missing",
			func(ctx SpecContext) {
				r := reader(ctx)
				Expect(read(r, `{"channel": "`+hidden.Name+`"}`).Channel).To(BeZero())
				quoted := strconv.Quote(hidden.Name)
				Expect(r.Err()).To(MatchError(ContainSubstring(quoted)))
			},
		)

		It("Should resolve each path once", func(ctx SpecContext) {
			r := reader(ctx)
			Expect(read(r, `{"channel": "`+root.Name+`"}`).Channel).
				To(Equal(root.Key()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Rename(ctx, root.Key(), UniqueChannelName(), false)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, root.Key(), root.Name, false)
				})).To(Succeed())
			})
			Expect(read(r, `{"channel": "`+root.Name+`"}`).Channel).
				To(Equal(root.Key()))
			Expect(r.Err()).To(Succeed())
		})

		It("Should read each folder once for all the paths through it",
			func(ctx SpecContext) {
				snap := &countingSnapshot{Snapshot: db}
				r := svc.NewLinkReader(ctx, snap, uuid.Nil(), readable)
				inSensors := stand + "." + sensors + "."
				read(r, `{"channel": "`+inSensors+nested.Name+`"}`)
				snap.reads = 0
				Expect(read(r, `{"list": [
					"`+stand+"."+top.Name+`",
					"`+inSensors+beside.Name+`"
				]}`).List).To(Equal([]channel.Key{top.Key(), beside.Key()}))
				// One read for each channel, and none for a folder.
				Expect(snap.reads).To(Equal(2))
				Expect(r.Err()).To(Succeed())
			})

		It("Should read paths through folders of one name in other folders",
			func(ctx SpecContext) {
				r := reader(ctx)
				inStand := stand + "." + sensors + "."
				atTop := sensors + "."
				Expect(read(r, `{"list": [
					"`+inStand+nested.Name+`",
					"`+atTop+twin.Name+`",
					"`+atTop+nested.Name+`",
					"`+inStand+twin.Name+`"
				]}`).List).To(Equal([]channel.Key{nested.Key(), twin.Key(), 0, 0}))
				Expect(r.Err()).To(SatisfyAll(
					MatchError(ContainSubstring(`"`+atTop+nested.Name+`"`)),
					MatchError(ContainSubstring(`"`+inStand+twin.Name+`"`)),
				))
			})

		It("Should read each path through a hidden folder as missing",
			func(ctx SpecContext) {
				r := reader(ctx)
				inSecretPath := stand + "." + hush + "." + inSecret.Name
				alsoSecretPath := stand + "." + hush + "." + alsoSecret.Name
				Expect(read(r, `{"list": ["`+inSecretPath+`", "`+alsoSecretPath+`"]}`).
					List).To(Equal([]channel.Key{0, 0}))
				Expect(r.Err()).To(SatisfyAll(
					MatchError(ContainSubstring(`"`+inSecretPath+`"`)),
					MatchError(ContainSubstring(`"`+alsoSecretPath+`"`)),
				))
			})

		It("Should fail a value that is not a key, a path, or null", func(
			ctx SpecContext,
		) {
			var v linkHolder
			Expect(json.Unmarshal(
				[]byte(`{"channel": true}`),
				&v,
				reader(ctx).Options(),
			)).To(MatchError(ContainSubstring("unmarshal JSON boolean into Go")))
		})

		It("Should read every channel when readable is nil", func(ctx SpecContext) {
			r := svc.NewLinkReader(ctx, db, uuid.Nil(), nil)
			Expect(read(r, `{"channel": "`+hidden.Name+`"}`).Channel).
				To(Equal(hidden.Key()))
			Expect(r.Err()).To(Succeed())
		})
	})

	Describe("Paths of exported links", func() {
		export := func(ctx SpecContext, snap gorp.Snapshot, v linkHolder) []byte {
			GinkgoHelper()
			return MustSucceed(json.Marshal(v, svc.LinkWriter(ctx, snap, nil)))
		}
		load := func(ctx SpecContext, data []byte) (linkHolder, error) {
			GinkgoHelper()
			r := svc.NewLinkReader(ctx, db, uuid.Nil(), nil)
			var v linkHolder
			Expect(json.Unmarshal(data, &v, r.Options())).To(Succeed())
			return v, r.Err()
		}

		It("Should read the channels of folders of one name back to their keys",
			func(ctx SpecContext) {
				shared, a := UniqueChannelName(), UniqueChannelName()
				b := UniqueChannelName()
				var top, inA, inB channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey := createFolder(ctx, tx, groupSvc, a, nil)
					bKey := createFolder(ctx, tx, groupSvc, b, nil)
					top = create(tx, ctx, new(
						createFolder(ctx, tx, groupSvc, shared, nil),
					))
					inA = create(tx, ctx, new(
						createFolder(ctx, tx, groupSvc, shared, &aKey),
					))
					inB = create(tx, ctx, new(
						createFolder(ctx, tx, groupSvc, shared, &bKey),
					))
					return nil
				})).To(Succeed())
				keys := []channel.Key{top.Key(), inA.Key(), inB.Key()}
				data := export(ctx, db, linkHolder{List: keys})
				Expect(data).To(MatchJSON(`{"channel": 0, "list": [` +
					strconv.Quote(shared+"."+top.Name) + `, ` +
					strconv.Quote(a+"."+shared+"."+inA.Name) + `, ` +
					strconv.Quote(b+"."+shared+"."+inB.Name) + `]}`))
				Expect(load(ctx, data)).To(Equal(linkHolder{List: keys}))
			},
		)

		It("Should refuse a file whose channel was renamed after its export",
			func(ctx SpecContext) {
				a := UniqueChannelName()
				var ch channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey := createFolder(ctx, tx, groupSvc, a, nil)
					ch = create(tx, ctx, &aKey)
					return nil
				})).To(Succeed())
				data := export(ctx, db, linkHolder{Channel: ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					return w.Rename(ctx, ch.Key(), UniqueChannelName(), false)
				})).To(Succeed())
				f, err := load(ctx, data)
				Expect(f).To(Equal(linkHolder{}))
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(ContainSubstring(
					"no channel is at " + strconv.Quote(a+"."+ch.Name),
				)))
			},
		)

		It("Should refuse a file whose channel moved to a new folder after its export",
			func(ctx SpecContext) {
				a, b := UniqueChannelName(), UniqueChannelName()
				var (
					ch   channel.Channel
					bKey group.Key
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey := createFolder(ctx, tx, groupSvc, a, nil)
					ch = create(tx, ctx, &aKey)
					bKey = createFolder(ctx, tx, groupSvc, b, nil)
					return nil
				})).To(Succeed())
				data := export(ctx, db, linkHolder{Channel: ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetGroup(ctx, &bKey, ch.Key())
				})).To(Succeed())
				f, err := load(ctx, data)
				Expect(f).To(Equal(linkHolder{}))
				Expect(err).To(MatchError(ContainSubstring(
					"no channel is at " + strconv.Quote(a+"."+ch.Name),
				)))
				moved := export(ctx, db, linkHolder{Channel: ch.Key()})
				Expect(load(ctx, moved)).To(Equal(linkHolder{Channel: ch.Key()}))
			},
		)

		It("Should read paths through a folder inside a folder of the same name",
			func(ctx SpecContext) {
				a := UniqueChannelName()
				var outer, inner channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					outerKey := createFolder(ctx, tx, groupSvc, a, nil)
					outer = create(tx, ctx, &outerKey)
					inner = create(tx, ctx, new(
						createFolder(ctx, tx, groupSvc, a, &outerKey),
					))
					return nil
				})).To(Succeed())
				nested := strconv.Quote(a + "." + a + "." + inner.Name)
				data := []byte(`{"list": [` + nested + `, ` +
					strconv.Quote(a+"."+outer.Name) + `, ` + nested + `]}`)
				Expect(load(ctx, data)).To(Equal(linkHolder{
					List: []channel.Key{inner.Key(), outer.Key(), inner.Key()},
				}))
			},
		)

		It("Should write a folder rename and a move only through the transaction that "+
			"holds them", func(ctx SpecContext) {
			a, b := UniqueChannelName(), UniqueChannelName()
			renamed := UniqueChannelName()
			var (
				inA, toB   channel.Channel
				aKey, bKey group.Key
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				aKey = createFolder(ctx, tx, groupSvc, a, nil)
				bKey = createFolder(ctx, tx, groupSvc, b, nil)
				inA = create(tx, ctx, &aKey)
				toB = create(tx, ctx, &aKey)
				return nil
			})).To(Succeed())
			tx := db.OpenTx()
			DeferClose(tx)
			Expect(groupSvc.NewWriter(tx).Rename(ctx, aKey, renamed)).To(Succeed())
			Expect(svc.NewWriter(tx).SetGroup(ctx, &bKey, toB.Key())).To(Succeed())
			f := linkHolder{List: []channel.Key{inA.Key(), toB.Key()}}
			Expect(export(ctx, tx, f)).To(MatchJSON(`{"channel": 0, "list": [` +
				strconv.Quote(renamed+"."+inA.Name) + `, ` +
				strconv.Quote(b+"."+toB.Name) + `]}`))
			Expect(export(ctx, db, f)).To(MatchJSON(`{"channel": 0, "list": [` +
				strconv.Quote(a+"."+inA.Name) + `, ` +
				strconv.Quote(a+"."+toB.Name) + `]}`))
		})
	})
})

var _ = Describe("Links of names of digits only", Ordered, func() {
	var (
		x        fixture
		channels map[string]channel.Channel
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		channels = map[string]channel.Channel{
			"2024":        x.createIn(ctx, "2024", nil),
			"007":         x.createIn(ctx, "007", nil),
			"99999999999": x.createIn(ctx, "99999999999", nil),
			"Years.2025":  x.createIn(ctx, "2025", x.folder(ctx, "Years", nil)),
		}
		// Other channels hold the keys that "2024" and "007" would read as, so a reader
		// that took them as keys would bind the wrong channel.
		for _, local := range []channel.LocalKey{2024, 7} {
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](x.db).Set(
				ctx,
				&channel.Channel{
					RawKey:   channel.Key(local),
					Name:     "key_" + channel.Key(local).String(),
					DataType: telem.Float32T,
					Virtual:  true,
				},
			)).To(Succeed())
		}
	})

	DescribeTable("Should write the path, and read it back as the same channel", func(
		ctx SpecContext,
		path string,
	) {
		ch := channels[path]
		data := MustSucceed(json.Marshal(
			linkHolder{Channel: ch.Key()},
			x.svc.LinkWriter(ctx, x.db, nil),
		))
		Expect(data).To(MatchJSON(`{"channel": "` + path + `"}`))
		r := x.svc.NewLinkReader(ctx, x.db, uuid.Nil(), nil)
		var v linkHolder
		Expect(json.Unmarshal(data, &v, r.Options())).To(Succeed())
		Expect(v.Channel).To(Equal(ch.Key()))
		Expect(r.Err()).To(Succeed())
	},
		Entry("a name of digits only at the top level", "2024"),
		Entry("a name with a leading zero at the top level", "007"),
		Entry("a name of digits past the largest key", "99999999999"),
		Entry("a name of digits only in a folder", "Years.2025"),
	)
})

// countingSnapshot counts the reads that pass through it.
type countingSnapshot struct {
	gorp.Snapshot
	reads int
}

func (s *countingSnapshot) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	s.reads++
	return s.Snapshot.Get(key, opts...)
}

func (s *countingSnapshot) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	s.reads++
	return s.Snapshot.OpenIterator(opts)
}

// sorted returns keys in ascending order.
func sorted(keys ...channel.Key) []channel.Key {
	slices.Sort(keys)
	return keys
}
