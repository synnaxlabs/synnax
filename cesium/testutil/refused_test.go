// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AppendRefusedSeal", func() {
	It("Should append an entry that an open refuses and a repair lists", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs)))
		id := cesium.WithIdentity(db.Identity().DB)
		Expect(db.Close(ctx)).To(Succeed())
		testutil.AppendRefusedSeal(fs)
		Expect(cesium.Open(ctx, "", cesium.WithFS(fs), id)).Error().
			To(Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRecordRefused)
			}))
		rep := MustSucceed(cesium.Repair(
			ctx,
			"",
			func(cesium.Report) bool { return false },
			cesium.WithFS(fs),
			id,
		))
		Expect(rep.BadFrames).To(BeEmpty())
		Expect(rep.Skipped).To(HaveExactElements(HaveField("Kind", "Seal")))
	})
})

var _ = Describe("AppendRecord", func() {
	It("Should append each record after the last entry", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs)))
		id := cesium.WithIdentity(db.Identity().DB)
		Expect(db.Close(ctx)).To(Succeed())
		testutil.AppendRecord(fs, 1, &log.Restart{})
		db = MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs), id))
		Expect(db.Close(ctx)).To(Succeed())
		testutil.AppendRecord(
			fs,
			1,
			&log.Create{Segment: 1, Key: 1, Clock: 1, Version: 99},
		)
		Expect(cesium.Open(ctx, "", cesium.WithFS(fs), id)).Error().
			To(MatchError(log.ErrUnknown))
	})
})

var _ = Describe("ChangeLog", func() {
	It("Should write the records that change returns, in valid frames", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs)))
		id := cesium.WithIdentity(db.Identity().DB)
		Expect(db.Close(ctx)).To(Succeed())
		testutil.AppendRecord(fs, 1, &log.Restart{})
		testutil.AppendRefusedSeal(fs)
		testutil.AppendRecord(fs, 1, &log.Restart{})
		testutil.ChangeLog(fs, 1, func(r log.Record) []log.Record {
			if _, ok := r.(*log.Seal); ok {
				return []log.Record{&log.Restart{}, &log.Restart{}}
			}
			return []log.Record{r}
		})
		restarts := 0
		testutil.ChangeLog(fs, 1, func(r log.Record) []log.Record {
			if _, ok := r.(*log.Restart); ok {
				restarts++
			}
			return []log.Record{r}
		})
		Expect(restarts).To(BeNumerically(">=", 4))
		db = MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs), id))
		Expect(db.Close(ctx)).To(Succeed())
	})
})
