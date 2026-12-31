// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("ServiceConfig", func() {
	full := func() commit.ServiceConfig {
		return commit.ServiceConfig{
			DB:    db,
			Clock: timetestutil.NewClock(time.Unix(1_700_000_000, 0)),
		}
	}
	Describe("Validate", func() {
		It("Should succeed when every field is set", func() {
			Expect(full().Validate()).To(Succeed())
		})
		DescribeTable(
			"Should refuse a config with no",
			func(drop func(*commit.ServiceConfig), message string) {
				cfg := full()
				drop(&cfg)
				Expect(cfg.Validate()).To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"DB",
				func(c *commit.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"clock",
				func(c *commit.ServiceConfig) { c.Clock = nil },
				"clock: must be non-nil",
			),
		)
	})
	Describe("Override", func() {
		It("Should take the fields that the other config sets", func() {
			cfg := full()
			merged := commit.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Clock).To(BeIdenticalTo(cfg.Clock))
		})
		It("Should keep the fields that the other config leaves out", func() {
			cfg := full()
			merged := cfg.Override(commit.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Clock).To(BeIdenticalTo(cfg.Clock))
		})
	})
})

var _ = Describe("OpenService", func() {
	It("Should read the system clock by default", func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		svc := MustOpen(commit.OpenService(ctx, commit.ServiceConfig{DB: other}))
		before := telem.NewTimeStamp(time.Now())
		c := commit.Commit{Hash: hashA}
		Expect(svc.NewWriter(other).Set(ctx, &c)).To(Succeed())
		Expect(c.Time).To(BeNumerically(">=", before))
	})
	It("Should fail with no DB", func(ctx SpecContext) {
		Expect(commit.OpenService(ctx)).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
})

var _ = Describe("Observe", func() {
	It("Should tell of a stored commit and of one that a delete takes", func(
		ctx SpecContext,
	) {
		stand3 := createProject(ctx)
		var changed []commit.Key
		DeferCleanup(svc.Observe().OnChange(func(
			_ context.Context,
			r gorp.TxReader[commit.Key, *commit.Commit],
		) {
			for c := range r {
				changed = append(changed, c.Key)
			}
		}))
		set(ctx, commit.Commit{Project: stand3, Hash: hashA})
		Expect(changed).To(Equal([]commit.Key{*stand3}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Delete(ctx, *stand3)
		})).To(Succeed())
		Expect(changed).To(Equal([]commit.Key{*stand3, *stand3}))
	})
})
