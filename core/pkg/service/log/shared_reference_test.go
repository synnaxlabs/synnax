// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	colortestutil "github.com/synnaxlabs/synnax/pkg/service/color/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = Describe("Text style references", func() {
	It("Should inline a deleted text style", func(ctx SpecContext) {
		gone := texttestutil.Create(ctx, db, textSvc, text.Style{
			Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
		})
		l := defaults.Fill(log.Log{
			Project:   &proj.Key,
			Name:      "styled",
			TextStyle: texttestutil.Ref(gone),
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return textSvc.NewWriter(tx).Delete(ctx, gone.Key)
		})).To(Succeed())
		var res log.Log
		Expect(svc.NewRetrieve().
			Where(log.MatchKeys(l.Key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(res.TextStyle).To(Equal(texttestutil.Fixed(20, 700)))
	})
})

var _ = Describe("Color references", func() {
	It(
		"Should inline a deleted named color into the channels that use it",
		func(ctx SpecContext) {
			gone := colortestutil.CreateNamed(ctx, db, colorSvc, "Fault", "#ff0000")
			kept := colortestutil.CreateNamed(ctx, db, colorSvc, "Nominal", "#00ff00")
			l := defaults.Fill(log.Log{
				Project: &proj.Key,
				Name:    "colored",
				Channels: []log.ChannelEntry{
					{Channel: ch1, Color: colortestutil.Ref(gone)},
					{Channel: ch2, Color: colortestutil.Ref(kept)},
				},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Delete(ctx, l.Key); err != nil {
						return err
					}
					return colorSvc.NewWriter(tx).Delete(ctx, kept.Key)
				})).To(Succeed())
			})
			rec := &Recorder[log.Key, log.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return colorSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res log.Log
			Expect(svc.NewRetrieve().
				Where(log.MatchKeys(l.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Channels[0].Color).To(Equal(
				&color.Ref{Variant: color.FixedRef{Value: gone.Light}},
			))
			Expect(res.Channels[1].Color).To(Equal(colortestutil.Ref(kept)))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(l.Key))
			Expect(seen[0].Actions).To(HaveLen(1))
			Expect(seen[0].Actions[0].Create).ToNot(BeNil())
			Expect(seen[0].Actions[0].Create.Log).To(Equal(res))
		},
	)
})
