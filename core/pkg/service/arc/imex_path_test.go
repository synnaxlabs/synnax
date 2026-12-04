// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ImEx paths", func() {
	// createIn creates a channel named name in a new top-level folder named folder.
	createIn := func(ctx context.Context, folder, name string) {
		GinkgoHelper()
		f := MustSucceed(groupSvc.CreateOrRetrieve(ctx, folder, resource.TypeChannel))
		ch := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			Group:       &f.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
	}
	// importText imports a file of version that holds an automation with the text raw,
	// and returns the text that the Core stored.
	importText := func(ctx context.Context, version imex.Version, raw string) string {
		GinkgoHelper()
		file := MustSucceed(json.Marshal(map[string]any{
			"version": version,
			"type":    "arc",
			"name":    "paths",
			"source": map[string]any{
				"mode": "text",
				"text": map[string]any{"raw": raw},
			},
		}))
		var env imex.Envelope
		Expect(json.Unmarshal(file, &env)).To(Succeed())
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = imexSvc.Import(
				ctx,
				tx,
				env,
				imex.ImportOptions{Parent: testParent},
			)
			return err
		})).To(Succeed())
		key := MustSucceed(uuid.Parse(id.Key))
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		return a.Base().Source.Variant.(arc.TextSource).Text.Materialize().Raw
	}

	It("Should write the path of a channel in a folder that an older file reads by a "+
		"bare name", func(ctx SpecContext) {
		folder, name := "plant_"+rand.Text(), channeltestutil.UniqueChannelName()
		createIn(ctx, folder, name)
		Expect(importText(ctx, 4, "func f() f32 { return "+name+" }")).
			To(Equal("func f() f32 { return " + folder + "." + name + " }"))
	})

	It("Should leave a bare name whose path Arc cannot read", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		createIn(ctx, "Stand "+rand.Text(), name)
		text := "func f() f32 { return " + name + " }"
		Expect(importText(ctx, 4, text)).To(Equal(text))
	})

	It("Should keep the text of a file of the path version", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		createIn(ctx, "plant_"+rand.Text(), name)
		text := "func f() f32 { return " + name + " }"
		Expect(importText(ctx, versions.PathVersion, text)).To(Equal(text))
	})
})
