// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"context"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Disk statuses", func() {
	var (
		store    statusStore
		reporter *fault.Reporter
		stop     func()
		since    telem.TimeStamp
	)
	start := func() {
		reporter = fault.New(fault.Config{})
		stop = StartRun(reporter.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		store = openStore(ctx)
		since = telem.Now() - telem.TimeStamp(35*telem.Minute)
		start()
	})
	// shown returns each status of a storage fault by its key.
	shown := func(ctx context.Context) map[string]status.Status[any] {
		GinkgoHelper()
		var found []status.Status[any]
		Expect(store.statuses.NewRetrieve[any]().
			Entries(&found).
			Exec(ctx, store.db)).To(Succeed())
		found = lo.Filter(found, func(st status.Status[any], _ int) bool {
			return strings.HasPrefix(st.Key, "storage_fault/")
		})
		return lo.KeyBy(found, func(st status.Status[any]) string { return st.Key })
	}
	beFull := func(since telem.TimeStamp) OmegaMatcher {
		return SatisfyAll(HaveLen(1), HaveKeyWithValue("storage_fault/disk_full",
			SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Data is not being saved"),
				HaveField("Description", "The disk is full. Live values and control "+
					"still work. Delete data to start saving again."),
				HaveField("Time", since),
			)))
	}
	// beUnsavedSince matches the one status of the stretch from since to about now.
	beUnsavedSince := func(since telem.TimeStamp) OmegaMatcher {
		return SatisfyAll(HaveLen(1), WithTransform(
			func(found map[string]status.Status[any]) status.Status[any] {
				return lo.Values(found)[0]
			},
			SatisfyAll(
				HaveField("Key", HavePrefix("storage_fault/unsaved/")),
				HaveField("Variant", status.VariantInfo),
				HaveField("Message", MatchRegexp(
					`^Data from .*%s to .*\d+:\d\d [AP]M .+ was not saved$`,
					since.Time().Local().Format("3:04 PM"),
				)),
				HaveField(
					"Description",
					ContainSubstring("The Core saves data again."),
				),
				HaveField("Time", WithTransform(
					telem.TimeStamp.Time,
					BeTemporally("~", time.Now(), time.Minute),
				)),
			),
		))
	}

	DescribeTable("Should warn of a disk that fills soon", func(
		ctx SpecContext,
		days int,
		left string,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(storage.DiskLowError{Days: days})
		Eventually(shown).WithArguments(ctx).Should(HaveKeyWithValue(
			"storage_fault/disk_low",
			SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Disk almost full"),
				HaveField("Description", "The disk fills in "+left+" at the current "+
					"rate. Delete data or add space."),
			),
		))
		reporter.Clear(storage.ErrDiskLow)
		Eventually(shown).WithArguments(ctx).Should(BeEmpty())
	},
		Entry("in days", 5, "about 5 days"),
		Entry("in one day", 1, "about 1 day"),
		Entry("today", 0, "less than a day"),
	)

	It("Should say that data is not saved, then which data was not", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(storage.DiskFullError{Since: since})
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
		reporter.Clear(storage.ErrDiskFull)
		Eventually(shown).WithArguments(ctx).Should(beUnsavedSince(since))
	})

	It("Should tell its owner when the disk is full and when it has room", func() {
		var told []bool
		r := fault.New(fault.Config{
			OnDiskFull: func(full bool) { told = append(told, full) },
		})
		r.Handle(storage.DiskLowError{Days: 1})
		r.Handle(errors.Wrap(cesium.ErrCleanFailed, "disk"))
		r.Clear(storage.ErrDiskLow)
		Expect(told).To(BeEmpty())
		r.Handle(errors.Wrap(storage.DiskFullError{Since: since}, "disk"))
		Expect(told).To(Equal([]bool{true}))
		r.Clear(storage.ErrDiskFull)
		Expect(told).To(Equal([]bool{true, false}))
	})

	It("Should keep the start of a full disk through a restart", func(ctx SpecContext) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(storage.DiskFullError{Since: since})
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
		stop()
		start()
		reporter.Handle(storage.DiskFullError{Since: telem.Now()})
		reporter.Bind(store.db, store.statuses)
		Consistently(shown).WithArguments(ctx).Should(beFull(since))
		reporter.Clear(storage.ErrDiskFull)
		Eventually(shown).WithArguments(ctx).Should(beUnsavedSince(since))
	})

	It("Should say which data was not saved after a restart that finds room", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(storage.DiskFullError{Since: since})
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
		stop()
		start()
		reporter.Bind(store.db, store.statuses)
		Eventually(shown).WithArguments(ctx).Should(beUnsavedSince(since))
	})

	It("Should raise the status of a full disk again after a person deletes it", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(storage.DiskFullError{Since: since})
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
		Expect(store.statuses.NewWriter(store.db).
			Delete(ctx, "storage_fault/disk_full")).To(Succeed())
		Expect(shown(ctx)).To(BeEmpty())
		reporter.Handle(storage.DiskFullError{Since: since})
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
	})

	DescribeTable("Should keep the start of a fault that storage reports again", func(
		ctx SpecContext,
		key string,
		first, second error,
		text string,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(first)
		Eventually(shown).WithArguments(ctx).Should(HaveKey(key))
		began := shown(ctx)[key].Time
		reporter.Handle(second)
		Eventually(shown).WithArguments(ctx).Should(HaveKeyWithValue(key, SatisfyAll(
			HaveField("Description", ContainSubstring(text)),
			HaveField("Time", began),
		)))
	},
		Entry(
			"when a low disk has fewer days left",
			"storage_fault/disk_low",
			storage.DiskLowError{Days: 5},
			storage.DiskLowError{Days: 4},
			"about 4 days",
		),
		Entry(
			"when one more checkpoint fails",
			"storage_fault/checkpoint",
			errors.Wrap(cesium.ErrCheckpointFailed, "first"),
			errors.Wrap(cesium.ErrCheckpointFailed, "second"),
			"Second",
		),
		Entry(
			"when a part still cannot be read",
			"storage_fault/part/7",
			cesium.PartError{ID: 7, Err: errors.New("first")},
			cesium.PartError{ID: 7, Err: errors.New("second")},
			"second",
		),
	)

	It("Should take the time of the last event of a kind that does not last", func(
		ctx SpecContext,
	) {
		const key = "storage_fault/log_sync"
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Wrap(cesium.ErrLogSyncFailed, "first"))
		Eventually(shown).WithArguments(ctx).Should(HaveKey(key))
		first := shown(ctx)[key].Time
		reporter.Handle(errors.Wrap(cesium.ErrLogSyncFailed, "second"))
		Eventually(shown).WithArguments(ctx).Should(HaveKeyWithValue(key,
			HaveField("Time", BeNumerically(">", first)),
		))
	})

	It("Should keep the start of a condition that lasts through a restart", func(
		ctx SpecContext,
	) {
		const key = "storage_fault/clean"
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Wrap(cesium.ErrCleanFailed, "first"))
		Eventually(shown).WithArguments(ctx).Should(HaveKey(key))
		began := shown(ctx)[key].Time
		stop()
		start()
		reporter.Handle(errors.Wrap(cesium.ErrCleanFailed, "second"))
		reporter.Bind(store.db, store.statuses)
		Eventually(shown).WithArguments(ctx).Should(HaveKeyWithValue(key, SatisfyAll(
			HaveField("Description", ContainSubstring("Second")),
			HaveField("Time", began),
		)))
	})

	It("Should keep the start of a condition when a new one comes with it", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Wrap(cesium.ErrCleanFailed, "first"))
		Eventually(shown).WithArguments(ctx).Should(HaveKey("storage_fault/clean"))
		began := shown(ctx)["storage_fault/clean"].Time
		stop()
		start()
		reporter.Handle(errors.Wrap(cesium.ErrCleanFailed, "second"))
		reporter.Handle(errors.Wrap(cesium.ErrRemoveFailed, "second"))
		reporter.Bind(store.db, store.statuses)
		Eventually(shown).WithArguments(ctx).Should(SatisfyAll(
			HaveKeyWithValue("storage_fault/clean", SatisfyAll(
				HaveField("Description", ContainSubstring("Second")),
				HaveField("Time", began),
			)),
			HaveKeyWithValue("storage_fault/remove",
				HaveField("Time", BeNumerically(">", began)),
			),
		))
	})

	It("Should name the days of a stretch of more than one day", func(ctx SpecContext) {
		since = telem.Now() - telem.TimeStamp(50*telem.Hour)
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Wrap(storage.DiskFullError{Since: since}, "disk"))
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
		reporter.Clear(storage.ErrDiskFull)
		Eventually(shown).WithArguments(ctx).Should(beUnsavedSince(since))
		Expect(lo.Values(shown(ctx))[0].Message).To(
			HavePrefix("Data from " + since.Time().Local().Format("Jan 2, 3:04 PM")),
		)
	})

	It("Should give the seconds of a stretch of less than a minute", func(
		ctx SpecContext,
	) {
		since = telem.Now() - telem.TimeStamp(3*telem.Second)
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(storage.DiskFullError{Since: since})
		Eventually(shown).WithArguments(ctx).Should(beFull(since))
		reporter.Clear(storage.ErrDiskFull)
		Eventually(shown).WithArguments(ctx).Should(HaveLen(1))
		Eventually(func() string { return lo.Values(shown(ctx))[0].Message }).Should(
			MatchRegexp(
				`^Data from .*%s to .*\d+:\d\d:\d\d [AP]M .+ was not saved$`,
				since.Time().Local().Format("3:04:05 PM"),
			),
		)
	})
})
