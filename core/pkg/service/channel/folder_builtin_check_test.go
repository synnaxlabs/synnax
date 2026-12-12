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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folders that hold a built-in name", func() {
	var (
		db        *gorp.DB
		svc       *channel.Service
		statusSvc *status.Service
		groupSvc  *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, node, db)
		statusSvc = cfg.Status
		svc = MustOpen(channel.OpenService(ctx, cfg))
	})
	builtin := func(name string) channel.Channel {
		return channel.Channel{Name: name, DataType: telem.JSONT, Virtual: true}
	}
	declare := func(ctx SpecContext, ch *channel.Channel) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Declare(ctx, ch)
		})
	}
	createFolder := func(ctx SpecContext, name string, parent *group.Key) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	folderName := func(ctx SpecContext, key group.Key) string {
		GinkgoHelper()
		var g group.Group
		Expect(groupSvc.NewRetrieve().
			Where(group.MatchKeys(key)).
			Entry(&g).
			Exec(ctx, db)).To(Succeed())
		return g.Name
	}
	retrieve := func(ctx SpecContext, key channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	// warnings returns the warning statuses with message that name the record named.
	warnings := func(ctx SpecContext, message, named string) []status.Status[any] {
		GinkgoHelper()
		var res []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().
			Where(status.MatchNames[any](named)).
			Entries(&res).
			Exec(ctx, db)).To(Succeed())
		kept := res[:0]
		for _, s := range res {
			if s.Message == message {
				kept = append(kept, s)
			}
		}
		return kept
	}

	// Names are unique in a folder, so Declare moves only the top-level holders of a
	// built-in's name.
	DescribeTable("Should move a top-level folder that holds the name, and keep the "+
		"name of a channel in a folder",
		func(ctx SpecContext, inside bool) {
			name := UniqueChannelName()
			top := createFolder(ctx, name, nil)
			parent := top.Key
			if !inside {
				parent = createFolder(ctx, UniqueChannelName(), nil).Key
			}
			held := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &parent,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &held)
			})).To(Succeed())
			ch := builtin(name)
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
			Expect(ch.Group).To(BeNil())
			kept := retrieve(ctx, held.Key())
			Expect(kept.Name).To(Equal(name))
			Expect(kept.Group).To(HaveValue(Equal(parent)))
			renamed := folderName(ctx, top.Key)
			Expect(renamed).ToNot(Equal(name))
			Expect(warnings(ctx, "Renamed channel", name)).To(BeEmpty())
			Expect(warnings(ctx, "Renamed folder", renamed)).To(HaveLen(1))
		},
		Entry("when the channel is in the folder", true),
		Entry("when the channel is in another folder", false),
	)

	It("Should move each of two top-level folders that hold two built-in names in one "+
		"transaction", func(ctx SpecContext) {
		first, second := createFolder(ctx, UniqueChannelName(), nil),
			createFolder(ctx, UniqueChannelName(), nil)
		a, b := builtin(first.Name), builtin(second.Name)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Declare(ctx, &a); err != nil {
				return err
			}
			return w.Declare(ctx, &b)
		})).To(Succeed())
		Expect(svc.IsBuiltin(a.Key())).To(BeTrue())
		Expect(svc.IsBuiltin(b.Key())).To(BeTrue())
		Expect(folderName(ctx, first.Key)).To(Equal(first.Name + "_2"))
		Expect(folderName(ctx, second.Key)).To(Equal(second.Name + "_2"))
	})

	It("Should move the folder once across two Declares of the built-in", func(
		ctx SpecContext,
	) {
		top := createFolder(ctx, UniqueChannelName(), nil)
		ch := builtin(top.Name)
		Expect(declare(ctx, &ch)).To(Succeed())
		again := builtin(top.Name)
		Expect(declare(ctx, &again)).To(Succeed())
		Expect(again.Key()).To(Equal(ch.Key()))
		Expect(folderName(ctx, top.Key)).To(Equal(top.Name + "_2"))
		Expect(warnings(ctx, "Renamed folder", top.Name+"_2")).To(HaveLen(1))
		Expect(warnings(ctx, "Renamed folder", top.Name+"_3")).To(BeEmpty())
	})

	DescribeTable("Should keep the folder name and write no warning when the Declare "+
		"that moves it rolls back",
		func(ctx SpecContext, end func(gorp.Tx) error) {
			top := createFolder(ctx, UniqueChannelName(), nil)
			ch := builtin(top.Name)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Declare(ctx, &ch); err != nil {
					return err
				}
				return end(tx)
			})).To(MatchError(errRollback))
			Expect(folderName(ctx, top.Key)).To(Equal(top.Name))
			Expect(warnings(ctx, "Renamed folder", top.Name+"_2")).To(BeEmpty())
			again := builtin(top.Name)
			Expect(declare(ctx, &again)).To(Succeed())
			Expect(svc.IsBuiltin(again.Key())).To(BeTrue())
			Expect(folderName(ctx, top.Key)).To(Equal(top.Name + "_2"))
			Expect(warnings(ctx, "Renamed folder", top.Name+"_2")).To(HaveLen(1))
		},
		Entry("when the transaction returns an error", bodyFails),
		Entry("when a later hook fails the commit", laterHookFails),
	)
})
