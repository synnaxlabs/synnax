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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// checkFile holds channel links as an exported file does.
type checkFile struct {
	Channel channel.Key   `json:"channel"`
	List    []channel.Key `json:"list,omitzero"`
}

var _ = Describe("Link checks", func() {
	var (
		db       *gorp.DB
		groupSvc *group.Service
		svc      *channel.Service
	)
	folder := func(
		ctx SpecContext,
		tx gorp.Tx,
		name string,
		parent *group.Key,
	) group.Key {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		Expect(groupSvc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
		return g.Key
	}
	create := func(
		ctx SpecContext,
		tx gorp.Tx,
		name string,
		g *group.Key,
	) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
		return ch
	}
	export := func(ctx SpecContext, snap gorp.Snapshot, f checkFile) []byte {
		GinkgoHelper()
		return MustSucceed(json.Marshal(f, svc.LinkWriter(ctx, snap, nil)))
	}
	load := func(ctx SpecContext, data []byte) (checkFile, error) {
		GinkgoHelper()
		r := svc.NewLinkReader(ctx, db, nil)
		var f checkFile
		Expect(json.Unmarshal(data, &f, r.Options())).To(Succeed())
		return f, r.Err()
	}
	open := func(ctx SpecContext, validateNames bool) {
		GinkgoHelper()
		node := testutil.NewNode(ctx)
		db = node.DB
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, node, node.DB)
		cfg.ValidateNames = new(validateNames)
		svc = MustOpen(channel.OpenService(ctx, cfg))
	}

	Describe("With the default name rules", Ordered, func() {
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			open(ctx, true)
		})

		It("Should read the channels of folders of one name back to their keys",
			func(ctx SpecContext) {
				shared, a := UniqueChannelName(), UniqueChannelName()
				b := UniqueChannelName()
				var top, inA, inB channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey := folder(ctx, tx, a, nil)
					bKey := folder(ctx, tx, b, nil)
					top = create(ctx, tx, UniqueChannelName(), new(
						folder(ctx, tx, shared, nil),
					))
					inA = create(ctx, tx, UniqueChannelName(), new(
						folder(ctx, tx, shared, &aKey),
					))
					inB = create(ctx, tx, UniqueChannelName(), new(
						folder(ctx, tx, shared, &bKey),
					))
					return nil
				})).To(Succeed())
				keys := []channel.Key{top.Key(), inA.Key(), inB.Key()}
				data := export(ctx, db, checkFile{List: keys})
				Expect(data).To(MatchJSON(`{"channel": 0, "list": [` +
					strconv.Quote(shared+"."+top.Name) + `, ` +
					strconv.Quote(a+"."+shared+"."+inA.Name) + `, ` +
					strconv.Quote(b+"."+shared+"."+inB.Name) + `]}`))
				Expect(load(ctx, data)).To(Equal(checkFile{List: keys}))
			},
		)

		It("Should refuse a file whose channel was renamed after its export",
			func(ctx SpecContext) {
				a := UniqueChannelName()
				var ch channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey := folder(ctx, tx, a, nil)
					ch = create(ctx, tx, UniqueChannelName(), &aKey)
					return nil
				})).To(Succeed())
				data := export(ctx, db, checkFile{Channel: ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					return w.Rename(ctx, ch.Key(), UniqueChannelName(), false)
				})).To(Succeed())
				f, err := load(ctx, data)
				Expect(f).To(Equal(checkFile{}))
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
					aKey := folder(ctx, tx, a, nil)
					ch = create(ctx, tx, UniqueChannelName(), &aKey)
					bKey = folder(ctx, tx, b, nil)
					return nil
				})).To(Succeed())
				data := export(ctx, db, checkFile{Channel: ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetGroup(ctx, &bKey, ch.Key())
				})).To(Succeed())
				f, err := load(ctx, data)
				Expect(f).To(Equal(checkFile{}))
				Expect(err).To(MatchError(ContainSubstring(
					"no channel is at " + strconv.Quote(a+"."+ch.Name),
				)))
				moved := export(ctx, db, checkFile{Channel: ch.Key()})
				Expect(load(ctx, moved)).To(Equal(checkFile{Channel: ch.Key()}))
			},
		)

		It("Should read paths through a folder inside a folder of the same name",
			func(ctx SpecContext) {
				a := UniqueChannelName()
				var outer, inner channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					outerKey := folder(ctx, tx, a, nil)
					outer = create(ctx, tx, UniqueChannelName(), &outerKey)
					inner = create(ctx, tx, UniqueChannelName(), new(
						folder(ctx, tx, a, &outerKey),
					))
					return nil
				})).To(Succeed())
				nested := strconv.Quote(a + "." + a + "." + inner.Name)
				data := []byte(`{"list": [` + nested + `, ` +
					strconv.Quote(a+"."+outer.Name) + `, ` + nested + `]}`)
				Expect(load(ctx, data)).To(Equal(checkFile{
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
				aKey = folder(ctx, tx, a, nil)
				bKey = folder(ctx, tx, b, nil)
				inA = create(ctx, tx, UniqueChannelName(), &aKey)
				toB = create(ctx, tx, UniqueChannelName(), &aKey)
				return nil
			})).To(Succeed())
			tx := db.OpenTx()
			DeferClose(tx)
			Expect(groupSvc.NewWriter(tx).Rename(ctx, aKey, renamed)).To(Succeed())
			Expect(svc.NewWriter(tx).SetGroup(ctx, &bKey, toB.Key())).To(Succeed())
			f := checkFile{List: []channel.Key{inA.Key(), toB.Key()}}
			Expect(export(ctx, tx, f)).To(MatchJSON(`{"channel": 0, "list": [` +
				strconv.Quote(renamed+"."+inA.Name) + `, ` +
				strconv.Quote(b+"."+toB.Name) + `]}`))
			Expect(export(ctx, db, f)).To(MatchJSON(`{"channel": 0, "list": [` +
				strconv.Quote(a+"."+inA.Name) + `, ` +
				strconv.Quote(a+"."+toB.Name) + `]}`))
		})

		It("Should read a path through a folder that took the name of a renamed one",
			func(ctx SpecContext) {
				a, z := UniqueChannelName(), UniqueChannelName()
				var (
					aKey          group.Key
					first, second channel.Channel
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey = folder(ctx, tx, a, nil)
					first = create(ctx, tx, UniqueChannelName(), &aKey)
					second = create(ctx, tx, UniqueChannelName(), &aKey)
					return nil
				})).To(Succeed())
				// One import reads the live database, as a bundle decode does, and
				// another writer changes the folders between two of its files. The
				// path of second names second both before and after that change.
				r := svc.NewLinkReader(ctx, db, nil)
				readPath := func(path string) channel.Key {
					GinkgoHelper()
					var f checkFile
					data := []byte(`{"channel": ` + strconv.Quote(path) + `}`)
					Expect(json.Unmarshal(data, &f, r.Options())).To(Succeed())
					return f.Channel
				}
				Expect(readPath(a + "." + first.Name)).To(Equal(first.Key()))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := groupSvc.NewWriter(tx).Rename(ctx, aKey, z); err != nil {
						return err
					}
					remade := folder(ctx, tx, a, nil)
					return svc.NewWriter(tx).SetGroup(ctx, &remade, second.Key())
				})).To(Succeed())
				Expect(readPath(a + "." + second.Name)).To(Equal(second.Key()))
				Expect(r.Err()).To(Succeed())
			},
		)

		It("Should read a path through a renamed kept folder as no channel",
			func(ctx SpecContext) {
				a, z := UniqueChannelName(), UniqueChannelName()
				var (
					aKey          group.Key
					first, second channel.Channel
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					aKey = folder(ctx, tx, a, nil)
					first = create(ctx, tx, UniqueChannelName(), &aKey)
					second = create(ctx, tx, UniqueChannelName(), &aKey)
					return nil
				})).To(Succeed())
				r := svc.NewLinkReader(ctx, db, nil)
				readPath := func(path string) channel.Key {
					GinkgoHelper()
					var f checkFile
					data := []byte(`{"channel": ` + strconv.Quote(path) + `}`)
					Expect(json.Unmarshal(data, &f, r.Options())).To(Succeed())
					return f.Channel
				}
				Expect(readPath(a + "." + first.Name)).To(Equal(first.Key()))
				// Another writer renames a, so second is at z.second, and makes an
				// empty folder a, so a.second names no channel.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := groupSvc.NewWriter(tx).Rename(ctx, aKey, z); err != nil {
						return err
					}
					folder(ctx, tx, a, nil)
					return nil
				})).To(Succeed())
				Expect(readPath(a + "." + second.Name)).To(BeZero())
				Expect(r.Err()).To(MatchError(ContainSubstring(
					"no channel is at " + strconv.Quote(a+"."+second.Name),
				)))
			},
		)
	})

	Describe("With channel name validation off", Ordered, func() {
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			open(ctx, false)
		})

		It("Should read a top-level channel named by digits only back to its key",
			func(ctx SpecContext) {
				var ch channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					ch = create(ctx, tx, "2024", nil)
					return nil
				})).To(Succeed())
				Expect(ch.Key()).ToNot(Equal(channel.Key(2024)))
				data := export(ctx, db, checkFile{Channel: ch.Key()})
				Expect(load(ctx, data)).To(Equal(checkFile{Channel: ch.Key()}))
			},
		)
	})
})
