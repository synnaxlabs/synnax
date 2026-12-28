// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Coverage", func() {
	var (
		tx     gorp.Tx
		writer cleanup.Writer
		rule   cleanup.Rule
		now    telem.TimeStamp
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		writer = svc.NewWriter(tx)
		now = telem.NewTimeStamp(clock.Now())
		rule = cleanup.Rule{Keep: new(30 * 24 * telem.Hour)}
		Expect(writer.Create(ctx, &rule)).To(Succeed())
	})
	// found returns what a pass finds at now.
	found := func() cleanup.Coverage {
		return cleanup.Coverage{
			Rule:     rule.Key,
			Channels: map[channel.Key]telem.TimeStamp{1: now, 2: now.Add(telem.Hour)},
			Kept: []cleanup.Kept{{
				TimeRange: telem.NewRangeSeconds(10, 20), Lost: new(now),
			}},
			Held: new(now),
		}
	}

	It("Should hold only the start of a rule that no pass has read",
		func(ctx SpecContext) {
			Expect(svc.Coverage(ctx, tx, rule.Key)).To(Equal(cleanup.Coverage{
				Rule: rule.Key, Starts: now.Add(cleanup.Grace),
			}))
		})

	It("Should store what a pass found, and leave the start as it is",
		func(ctx SpecContext) {
			c := found()
			c.Starts = now
			want := found()
			want.Starts = now.Add(cleanup.Grace)
			Expect(writer.SetCoverage(ctx, c)).To(Equal(want))
			Expect(svc.Coverage(ctx, tx, rule.Key)).To(Equal(want))
			c = cleanup.Coverage{Rule: rule.Key}
			want = cleanup.Coverage{Rule: rule.Key, Starts: want.Starts}
			Expect(writer.SetCoverage(ctx, c)).To(Equal(want))
			Expect(svc.Coverage(ctx, tx, rule.Key)).To(Equal(want))
		})

	It("Should keep what a pass found when a person shortens the rule",
		func(ctx SpecContext) {
			Expect(writer.SetCoverage(ctx, found())).Error().ToNot(HaveOccurred())
			clock.Advance(telem.Hour.Duration())
			Expect(writer.Apply(ctx, rule.Key, set("keep", telem.Hour))).To(Succeed())
			want := found()
			want.Starts = now.Add(telem.Hour + cleanup.Grace)
			Expect(svc.Coverage(ctx, tx, rule.Key)).To(Equal(want))
		})

	It("Should start a rule that lost its record 24 hours from each read",
		func(ctx SpecContext) {
			Expect(gorp.WrapWriter[cleanup.Key, *cleanup.Coverage](tx).
				Delete(ctx, rule.Key)).To(Succeed())
			for range 2 {
				clock.Advance(telem.Hour.Duration())
				now = telem.NewTimeStamp(clock.Now())
				Expect(svc.Coverage(ctx, tx, rule.Key)).To(Equal(cleanup.Coverage{
					Rule: rule.Key, Starts: now.Add(cleanup.Grace),
				}))
			}
			c := cleanup.Coverage{Rule: rule.Key, Starts: now.Add(cleanup.Grace)}
			Expect(writer.SetCoverage(ctx, c)).To(Equal(c))
			clock.Advance(telem.Hour.Duration())
			Expect(svc.Coverage(ctx, tx, rule.Key)).To(Equal(c))
		})

	It("Should go with its rule", func(ctx SpecContext) {
		stored := gorp.WrapReader[cleanup.Key, *cleanup.Coverage](tx)
		Expect(stored.Get(ctx, rule.Key)).To(HaveField("Rule", rule.Key))
		Expect(writer.Delete(ctx, rule.Key)).To(Succeed())
		Expect(stored.Get(ctx, rule.Key)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should refuse a record of a rule that does not exist", func(ctx SpecContext) {
		c := cleanup.Coverage{Rule: uuid.New(), Starts: now}
		Expect(writer.SetCoverage(ctx, c)).Error().
			To(MatchError(ContainSubstring(c.Rule.String())))
	})
})
