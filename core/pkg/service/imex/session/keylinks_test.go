// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("KeyLinks", func() {
	// open opens a service layer over n with two channels.
	open := func(ctx SpecContext, n testutil.Node) (*service.Layer, []channel.Channel) {
		GinkgoHelper()
		l := MustOpenContext(layer.Open(ctx, n))
		chs := []channel.Channel{
			{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
			{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		return l, chs
	}
	// decode decodes a log file with name that holds keys.
	decode := func(imp *session.Import, name string, keys ...channel.Key) {
		GinkgoHelper()
		entries := make([]map[string]any, len(keys))
		for i, k := range keys {
			entries[i] = map[string]any{"channel": k}
		}
		var env imex.Envelope
		Expect(json.Unmarshal(MustSucceed(json.Marshal(map[string]any{
			"version": 2, "type": "log", "name": "Pressures", "channels": entries,
		})), &env)).To(Succeed())
		MustSucceed(imp.Decode(env, name))
	}

	It("Should name the channel that each raw key of each file reaches", func(
		ctx SpecContext,
	) {
		n := testutil.NewUpgradedNode(ctx)
		l, chs := open(ctx, n)
		first, hidden := chs[0], chs[1]
		const lost = channel.Key(4_000_000)
		imp := session.NewImport(
			ctx, l.ImEx, l.Channel, n.DB, uuid.Nil(),
			func(id resource.ID) bool { return id != hidden.ResourceID() },
		)
		imp.DropNew()
		decode(imp, "A.json", first.Key(), lost, first.Key())
		decode(imp, "B.json")
		decode(imp, "C.json", first.Key(), hidden.Key())
		Expect(imp.KeyLinks()).To(ConsistOf(
			session.KeyLink{File: "A.json", Key: first.Key(), Path: first.Name},
			session.KeyLink{File: "A.json", Key: lost, Dropped: true},
			session.KeyLink{File: "C.json", Key: first.Key(), Path: first.Name},
			session.KeyLink{File: "C.json", Key: hidden.Key()},
		))
	})

	It("Should list each raw key once for a file that it decodes twice", func(
		ctx SpecContext,
	) {
		n := testutil.NewUpgradedNode(ctx)
		l, chs := open(ctx, n)
		imp := session.NewImport(ctx, l.ImEx, l.Channel, n.DB, uuid.Nil(), nil)
		decode(imp, "A.json", chs[0].Key())
		decode(imp, "B.json", chs[1].Key())
		decode(imp, "A.json", chs[0].Key(), chs[1].Key())
		Expect(imp.KeyLinks()).To(ConsistOf(
			session.KeyLink{File: "A.json", Key: chs[0].Key(), Path: chs[0].Name},
			session.KeyLink{File: "A.json", Key: chs[1].Key(), Path: chs[1].Name},
			session.KeyLink{File: "B.json", Key: chs[1].Key(), Path: chs[1].Name},
		))
	})

	It("Should drop each raw key on a new Core", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		l, chs := open(ctx, n)
		imp := session.NewImport(ctx, l.ImEx, l.Channel, n.DB, uuid.Nil(), nil)
		imp.DropNew()
		decode(imp, "A.json", chs[0].Key())
		Expect(imp.KeyLinks()).To(Equal([]session.KeyLink{
			{File: "A.json", Key: chs[0].Key(), Dropped: true},
		}))
	})
})

var _ = Describe("ReportKeyLinks", func() {
	report := func(ctx SpecContext, links ...session.KeyLink) []status.Status[any] {
		GinkgoHelper()
		n := testutil.NewNode(ctx)
		l := MustOpenContext(layer.Open(ctx, n))
		tx := DeferClose(n.DB.OpenTx())
		proj := project.Project{Name: "Fridge"}
		Expect(l.Project.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
		Expect(session.ReportKeyLinks(
			ctx,
			tx,
			imex.ImportOptions{
				Allows: func(access.Action, resource.ID) bool { return true },
			},
			l.Status,
			l.Resource,
			alamos.Instrumentation{},
			proj.ResourceID(),
			links,
		)).To(Succeed())
		var found []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().
			Where(status.MatchNames[any]("Fridge")).
			Entries(&found).
			Exec(ctx, tx)).To(Succeed())
		return found
	}

	It("Should list the links that are kept apart from those that are empty", func(
		ctx SpecContext,
	) {
		found := report(
			ctx,
			session.KeyLink{File: "A.json", Key: 5, Path: "Plant.igniter"},
			session.KeyLink{File: "A.json", Key: 6, Dropped: true},
			session.KeyLink{File: "B.json", Key: 7},
		)
		Expect(found).To(HaveLen(1))
		Expect(found[0].Variant).To(Equal(status.VariantWarning))
		Expect(found[0].Message).To(Equal("Imported with links by channel key"))
		Expect(found[0].Description).To(Equal(
			"The file names the channels below by key, and a key can be another " +
				"channel on another Core. Check each one before you use it.\n" +
				"- `A.json`: key 5 is `Plant.igniter`\n- `B.json`: key 7\n\n" +
				"The import left out the links below, because this Core has no " +
				"channel from v0.62 with the key. Link each one again before you use " +
				"it.\n- `A.json`: key 6",
		))
	})

	It("Should write nothing for no link", func(ctx SpecContext) {
		Expect(report(ctx)).To(BeEmpty())
	})
})
