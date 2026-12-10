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

var _ = Describe("Check: a kept bare name after its folder is renamed", func() {
	It("Should keep refusing the bare name of the one channel that holds it after a "+
		"rename makes its folder readable and a top-level channel takes the name",
		func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			stand := MustSucceed(groupSvc.CreateOrRetrieve(
				ctx,
				"Stand "+rand.Text(),
				resource.TypeChannel,
			))
			chs := make([]channel.Channel, 0, 2)
			chs = append(chs, channel.Channel{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       &stand.Key,
			})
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
			Expect(textOf(a.Base()).Materialize().Raw).To(Equal(raw))
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring(`"` + stand.Name + "." + name + `"`)))
			renamed := "stand_" + rand.Text()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Rename(ctx, stand.Key, renamed)
			})).To(Succeed())
			Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
				To(Succeed())
			Expect(textOf(a.Base()).Materialize().Raw).To(Equal(raw))
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring(renamed + "." + name)))
			chs = append(chs, channel.Channel{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &chs[1])
			})).To(Succeed())
			Expect(svc.CompileProgram(ctx, key)).Error().To(MatchError(SatisfyAll(
				ContainSubstring(`"`+name+`"`),
				ContainSubstring(`"`+renamed+"."+name+`"`),
			)))
		})
})
