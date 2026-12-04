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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: an edit from the path of a listed channel to its bare name",
	func() {
		var editor uint32 = 900
		retrieve := func(ctx SpecContext, key arc.Key) arc.Base {
			GinkgoHelper()
			var a arc.Arc
			Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
				To(Succeed())
			return a.Base()
		}
		reads := func(ctx SpecContext, key arc.Key) func() []channel.Key {
			return func() []channel.Key { return retrieve(ctx, key).Reads }
		}
		// overwrite replaces the text of the Arc with key by raw.
		overwrite := func(ctx SpecContext, key arc.Key, raw string) {
			GinkgoHelper()
			doc := textOf(retrieve(ctx, key)).Doc
			editor++
			client := crdt.New(editor)
			client.Load(doc.Inserts, doc.Deletes)
			deletes := client.Delete(0, client.Len())
			inserts := client.Insert(0, raw)
			acts := make([]arc.Action, 0, len(deletes)+len(inserts))
			for _, op := range deletes {
				acts = append(
					acts,
					arc.NewDeleteCharAction(arc.DeleteCharPayload{ID: op.ID}),
				)
			}
			for _, op := range inserts {
				acts = append(acts, arc.NewInsertCharAction(arc.InsertCharPayload{
					ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
				}))
			}
			Expect(dispatch(ctx, key, "guard_moved", acts)).To(Succeed())
		}

		// refused stores an Arc that reads the path of a channel in a folder, waits for
		// its lists, and edits the path to the bare name, which a top-level channel
		// also
		// holds. It returns the key of the Arc, the top-level channel, and the text.
		refused := func(ctx SpecContext) (arc.Key, channel.Key, string) {
			GinkgoHelper()
			name := channeltestutil.UniqueChannelName()
			plant := MustSucceed(groupSvc.CreateOrRetrieve(
				ctx,
				"plant_"+rand.Text(),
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
					Group:       &plant.Key,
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
			path := plant.Name + "." + name
			a := newAutomation(arc.Base{
				Name: "guard_moved",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "func f() f32 { return " + path + " }"},
				}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			key := a.Base().Key
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			})
			Eventually(reads(ctx, key)).Should(Equal([]channel.Key{chs[1].Key()}))
			bare := "func f() f32 { return " + name + " }"
			overwrite(ctx, key, bare)
			Expect(svc.CompileProgram(ctx, key)).Error().To(MatchError(SatisfyAll(
				ContainSubstring(
					`"`+name+`" now reads a channel that is not in a folder, `+
						`but it read channel "`+path+`" before`,
				),
				ContainSubstring(
					`write the path "`+path+`" to read that channel. to read `+
						`the channel that is not in a folder, remove "`+name+`" and save a `+
						`text that builds with no errors. then add "`+name+`" again`,
				),
			)))
			return key, chs[0].Key(), bare
		}

		It("Should read the top-level channel after a save without the name that "+
			"builds, as the hint says", func(ctx SpecContext) {
			key, top, bare := refused(ctx)
			overwrite(ctx, key, "func f() f32 { return 1.0 }")
			Eventually(reads(ctx, key)).Should(BeEmpty())
			overwrite(ctx, key, bare)
			program := MustSucceed(svc.CompileProgram(ctx, key)).Program
			Expect(program.IR.Functions[0].Channels.Read).To(HaveKey(uint32(top)))
		})

		It("Should keep refusing the bare name after a save without it that does not "+
			"build, since the lists follow the last build that succeeded", func(
			ctx SpecContext,
		) {
			key, _, bare := refused(ctx)
			overwrite(ctx, key, "func f() f32 { return  }")
			// Forty times the resync delay of the suite.
			time.Sleep(200 * time.Millisecond)
			overwrite(ctx, key, bare)
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("now reads a channel that is not in a folder")))
		})
	},
)
