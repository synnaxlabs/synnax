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
	arclang "github.com/synnaxlabs/arc"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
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

var _ = Describe("Check: a bare name that an older Arc file import keeps", func() {
	It("Should refuse to compile the bare name when a top-level channel holds it, "+
		"and the channel of the name in a folder that Arc cannot read has a higher key",
		func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			stand := MustSucceed(groupSvc.CreateOrRetrieve(
				ctx,
				"Stand "+rand.Text(),
				resource.TypeChannel,
			))
			chs := []channel.Channel{
				{
					Name:        name,
					DataType:    telem.Float32T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				},
				{
					Name:        name,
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
			Expect(chs[1].Key()).To(BeNumerically(">", chs[0].Key()))
			raw := "func f() f32 { return " + name + " }"
			file := MustSucceed(json.Marshal(map[string]any{
				"version": 4,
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
			stored := textOf(a.Base()).Materialize()
			Expect(stored.Raw).To(Equal(raw))
			Expect(arclang.CompileText(
				ctx,
				stored,
				symboltestutil.NewRoot(channelSvc.NewArcSymbolResolver(db)),
			)).Error().To(MatchError(ContainSubstring(`no channel at "` + name + `"`)))
		})
})
