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
	"crypto/rand"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the lists of an imported older Arc file", func() {
	It("Should list a channel in a folder that Arc cannot read when the text writes "+
		"it by a bare name", func(ctx SpecContext) {
		stand := MustSucceed(groupSvc.CreateOrRetrieve(
			ctx,
			"Stand "+rand.Text(),
			resource.TypeChannel,
		))
		src, dst := channeltestutil.UniqueChannelName(), channeltestutil.UniqueChannelName()
		chs := []channel.Channel{
			{
				Name:        src,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			},
			{
				Name:        dst,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       &stand.Key,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			for i := range chs {
				if err := w.Create(ctx, &chs[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				for _, k := range channel.KeysFromChannels(chs) {
					if err := w.Delete(ctx, k, false); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
		})
		raw := src + " -> " + dst
		file := MustSucceed(json.Marshal(map[string]any{
			"version": 4,
			"type":    "arc",
			"name":    "lists",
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
		b := a.Base()
		Expect(textOf(b).Materialize().Raw).To(Equal(raw))
		Expect(b.Reads).To(BeEmpty())
		Expect(b.Writes).To(Equal([]channel.Key{chs[1].Key()}))
	})
})
