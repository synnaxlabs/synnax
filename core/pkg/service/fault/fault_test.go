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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reporter", func() {
	var (
		store    statusStore
		reporter *fault.Reporter
	)
	BeforeEach(func(ctx SpecContext) {
		store = openStore(ctx)
		reporter = fault.New(fault.Config{})
		DeferCleanup(StartRun(reporter.Run))
	})
	// raised returns the status of key.
	raised := func(ctx context.Context, key string) (status.Status[any], error) {
		var st status.Status[any]
		err := store.statuses.NewRetrieve[any]().
			Where(status.MatchKeys[any](key)).
			Entry(&st).
			Exec(ctx, store.db)
		return st, err
	}

	It("Should hold each error until Bind, then raise its status", func(
		ctx SpecContext,
	) {
		reporter.Handle(errors.New("disk failed a write"))
		Consistently(func() error {
			_, err := raised(ctx, "storage_fault/other")
			return err
		}).Should(MatchError(query.ErrNotFound))
		reporter.Bind(store.db, store.statuses)
		Eventually(raised).WithArguments(ctx, "storage_fault/other").Should(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Storage fault"),
			HaveField("Description", "disk failed a write"),
		))
	})

	It("Should update the status of a kind in place on a repeat", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		for i := range 100 {
			reporter.Handle(errors.Wrapf(cesium.ErrDeletesDamaged, "try %d", i))
		}
		Eventually(raised).WithArguments(ctx, "storage_fault/deletes").
			Should(HaveField("Description", ContainSubstring("try 99")))
		var found []status.Status[any]
		Expect(store.statuses.NewRetrieve[any]().
			Entries(&found).
			Exec(ctx, store.db)).To(Succeed())
		Expect(lo.Filter(found, func(st status.Status[any], _ int) bool {
			return strings.HasPrefix(st.Key, "storage_fault")
		})).To(HaveLen(1))
	})

	It("Should delete in its first pass each condition status that this start did not "+
		"report, and keep the rest", func(ctx SpecContext) {
		Expect(store.db.WithTx(ctx, func(tx gorp.Tx) error {
			w := store.statuses.NewWriter(tx)
			for _, key := range []string{
				"storage_fault/remove",
				"storage_fault/clean",
				"storage_fault/checkpoint",
				"storage_fault/metadata/7",
				"storage_fault/place/9",
				"storage_fault/torn/9",
				"storage_fault/missing_file/9",
				"storage_fault/log_sync",
				"storage_fault/other",
				"storage_fault/converted",
				"storage_fault/moved_aside",
				"storage_fault/unread",
				"channel_kept_data",
			} {
				if err := w.Set(ctx, &status.Status[any]{
					Key:     key,
					Variant: status.VariantError,
					Message: "From an earlier run",
					Time:    telem.Now(),
				}); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		reporter.Handle(cesium.ChannelError{
			Key: 7,
			Err: errors.Wrap(cesium.ErrMetaInvalid, "no metadata file"),
		})
		reporter.Bind(store.db, store.statuses)
		Eventually(func() error {
			_, err := raised(ctx, "storage_fault/remove")
			return err
		}).Should(MatchError(query.ErrNotFound))
		for _, key := range []string{
			"storage_fault/clean",
			"storage_fault/place/9",
			"storage_fault/converted",
			"storage_fault/moved_aside",
		} {
			Expect(raised(ctx, key)).Error().To(MatchError(query.ErrNotFound), key)
		}
		Expect(raised(ctx, "storage_fault/checkpoint")).
			To(HaveField("Message", "From an earlier run"))
		Expect(raised(ctx, "storage_fault/unread")).
			To(HaveField("Message", "From an earlier run"))
		Expect(raised(ctx, "storage_fault/metadata/7")).
			To(HaveField("Message", Not(Equal("From an earlier run"))))
		MustSucceed(raised(ctx, "channel_kept_data"))
		Expect(raised(ctx, "storage_fault/torn/9")).
			To(HaveField("Message", "From an earlier run"))
		Expect(raised(ctx, "storage_fault/missing_file/9")).
			To(HaveField("Message", "From an earlier run"))
		Expect(raised(ctx, "storage_fault/log_sync")).
			To(HaveField("Message", "From an earlier run"))
		Expect(raised(ctx, "storage_fault/other")).
			To(HaveField("Message", "From an earlier run"))
		reporter.Handle(errors.Wrap(cesium.ErrDeletesDamaged, "later in the run"))
		Eventually(raised).WithArguments(ctx, "storage_fault/deletes").
			Should(HaveField("Description", ContainSubstring("later in the run")))
		MustSucceed(raised(ctx, "storage_fault/metadata/7"))
		reporter.Clear(cesium.ErrCheckpointFailed)
		Eventually(func() error {
			_, err := raised(ctx, "storage_fault/checkpoint")
			return err
		}).Should(MatchError(query.ErrNotFound))
	})

	It("Should raise one status for each channel whose truncation failed, and delete "+
		"them at a start that reports none", func(ctx SpecContext) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(truncateFailed(7))
		reporter.Handle(truncateFailed(9))
		Eventually(raised).WithArguments(ctx, "storage_fault/truncate/7").
			Should(HaveField("Description", ContainSubstring("channel 7")))
		Eventually(raised).WithArguments(ctx, "storage_fault/truncate/9").
			Should(HaveField("Description", ContainSubstring("channel 9")))
		next := fault.New(fault.Config{})
		DeferCleanup(StartRun(next.Run))
		next.Bind(store.db, store.statuses)
		gone := func(ctx context.Context, key string) error {
			_, err := raised(ctx, key)
			return err
		}
		Eventually(gone).WithArguments(ctx, "storage_fault/truncate/7").
			Should(MatchError(query.ErrNotFound))
		Eventually(gone).WithArguments(ctx, "storage_fault/truncate/9").
			Should(MatchError(query.ErrNotFound))
	})

	It("Should raise one status for each channel of a drop that takes samples from "+
		"several channels", func(ctx SpecContext) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Join(samplesDropped(7, 3), samplesDropped(9, 5)))
		Eventually(raised).WithArguments(ctx, "storage_fault/samples_dropped/7").
			Should(HaveField("Description", SatisfyAll(
				ContainSubstring("samples of channel 7"),
				ContainSubstring("count 3"),
				Not(ContainSubstring("count 5")),
			)))
		Eventually(raised).WithArguments(ctx, "storage_fault/samples_dropped/9").
			Should(HaveField("Description", SatisfyAll(
				ContainSubstring("samples of channel 9"),
				ContainSubstring("count 5"),
				Not(ContainSubstring("count 3")),
			)))
	})

	It("Should raise one status for each channel whose samples a failed sync took "+
		"back, also when the log sync failed", func(ctx SpecContext) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Join(
			samplesTakenBack(7, errors.New("disk failed")),
			samplesTakenBack(9, cesium.ErrLogSyncFailed),
		))
		Eventually(raised).WithArguments(ctx, "storage_fault/samples_taken_back/7").
			Should(HaveField("Description", SatisfyAll(
				ContainSubstring("samples of channel 7"),
				ContainSubstring("disk failed"),
			)))
		Eventually(raised).WithArguments(ctx, "storage_fault/samples_taken_back/9").
			Should(HaveField("Description", SatisfyAll(
				ContainSubstring("samples of channel 9"),
				Not(ContainSubstring("disk failed")),
			)))
	})

	It("Should name every segment that one failed sync took back from a channel in "+
		"its status", func(ctx SpecContext) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.Join(
			samplesTakenBack(7, errors.New("first segment")),
			samplesTakenBack(7, errors.New("second segment")),
			samplesTakenBack(9, errors.New("third segment")),
		))
		Eventually(raised).WithArguments(ctx, "storage_fault/samples_taken_back/7").
			Should(HaveField("Description", SatisfyAll(
				ContainSubstring("samples of channel 7"),
				ContainSubstring("first segment"),
				ContainSubstring("second segment"),
				Not(ContainSubstring("third segment")),
			)))
		Eventually(raised).WithArguments(ctx, "storage_fault/samples_taken_back/9").
			Should(HaveField("Description", SatisfyAll(
				ContainSubstring("third segment"),
				Not(ContainSubstring("first segment")),
			)))
	})

	It("Should raise one status for a join with a member that is not a channel error",
		func(ctx SpecContext) {
			reporter.Bind(store.db, store.statuses)
			reporter.Handle(
				errors.Join(samplesDropped(7, 3), errors.New("disk failed")),
			)
			Eventually(raised).WithArguments(ctx, "storage_fault/samples_dropped/7").
				Should(HaveField("Description", ContainSubstring("disk failed")))
		})

	It("Should delete the status of a fault that cleared, and raise it again at a "+
		"later fault", func(ctx SpecContext) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(checkpointFailed("disk failed a sync"))
		Eventually(raised).WithArguments(ctx, "storage_fault/checkpoint").
			Should(HaveField("Message", "Checkpointing stopped"))
		reporter.Clear(cesium.ErrCheckpointFailed)
		Eventually(func() error {
			_, err := raised(ctx, "storage_fault/checkpoint")
			return err
		}).Should(MatchError(query.ErrNotFound))
		reporter.Handle(checkpointFailed("disk failed a sync again"))
		Eventually(raised).WithArguments(ctx, "storage_fault/checkpoint").
			Should(HaveField("Description", ContainSubstring("a sync again")))
	})

	It("Should keep every status at the clear of a fault of no known kind", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(errors.New("disk failed a write"))
		reporter.Clear(errors.New("a fault of no known kind"))
		reporter.Handle(checkpointFailed("disk failed a sync"))
		Eventually(raised).WithArguments(ctx, "storage_fault/checkpoint").
			Should(HaveField("Message", "Checkpointing stopped"))
		Expect(raised(ctx, "storage_fault/other")).
			To(HaveField("Description", "disk failed a write"))
	})

	It("Should delete a cleared status at a later pass when the delete failed", func(
		ctx SpecContext,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(checkpointFailed("disk failed a sync"))
		Eventually(raised).WithArguments(ctx, "storage_fault/checkpoint").
			Should(HaveField("Message", "Checkpointing stopped"))
		next := fault.New(fault.Config{})
		DeferCleanup(StartRun(next.Run))
		next.Clear(cesium.ErrCheckpointFailed)
		flaky := &failingKV{DB: store.kv}
		flaky.fail.Store(true)
		next.Bind(gorp.Wrap(
			flaky,
			gorp.WithCodec(encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec)),
		), store.statuses)
		Eventually(flaky.failed.Load).Should(BeNumerically(">", 0))
		MustSucceed(raised(ctx, "storage_fault/checkpoint"))
		flaky.fail.Store(false)
		Eventually(func() error {
			_, err := raised(ctx, "storage_fault/checkpoint")
			return err
		}).WithTimeout(5 * time.Second).Should(MatchError(query.ErrNotFound))
	})

	It("Should raise the statuses of a pass whose write failed at a later pass", func(
		ctx SpecContext,
	) {
		flaky := &failingKV{DB: store.kv}
		flaky.fail.Store(true)
		reporter.Bind(gorp.Wrap(
			flaky,
			gorp.WithCodec(encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec)),
		), store.statuses)
		reporter.Handle(cesium.ChannelError{
			Key: 7,
			Err: errors.Wrap(cesium.ErrMetaInvalid, "no metadata file"),
		})
		Eventually(flaky.failed.Load).Should(BeNumerically(">", 0))
		flaky.fail.Store(false)
		Eventually(raised).
			WithArguments(ctx, "storage_fault/metadata/7").
			WithTimeout(5 * time.Second).
			Should(HaveField("Variant", status.VariantError))
	})

	DescribeTable("Should raise the status of each kind of fault", func(
		ctx SpecContext,
		err error,
		key, message string,
		description types.GomegaMatcher,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(err)
		Eventually(raised).WithArguments(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", message),
			HaveField("Description", description),
		))
	},
		Entry(
			"a failed removal of a deleted channel's files",
			errors.Mark(errors.New("disk failed"), cesium.ErrRemoveFailed),
			"storage_fault/remove",
			"Failed to delete the data of deleted channels",
			Equal("disk failed"),
		),
		Entry(
			"a failed clean of files that hold no data",
			cleanFailed(),
			"storage_fault/clean",
			"Failed to clean unused storage files",
			SatisfyAll(
				ContainSubstring("clean the files, or the ends of files, that"),
				ContainSubstring("or for old logs a later log switch"),
				ContainSubstring("clears at the next start that does not report"),
				ContainSubstring("disk failed a removal"),
			),
		),
		Entry(
			"damaged records of deletes",
			errors.Wrap(cesium.ErrDeletesDamaged, "2 damaged batches"),
			"storage_fault/deletes",
			"Found damaged channel deletes",
			ContainSubstring("2 damaged batches"),
		),
		Entry(
			"a skipped channel directory",
			cesium.ChannelError{
				Key: 7,
				Err: errors.Wrap(cesium.ErrMetaInvalid, "no metadata file"),
			},
			"storage_fault/metadata/7",
			"Skipped a channel whose metadata or index is invalid",
			SatisfyAll(
				ContainSubstring("directory of channel 7"),
				ContainSubstring("Its files stay"),
				ContainSubstring("crash during a channel create"),
			),
		),
		Entry(
			"domains that a crash left torn",
			cesium.ChannelError{
				Key: 7,
				Err: errors.Mark(
					errors.New("dropped 1 of 2 domain pointers"),
					cesium.ErrTornDomains,
				),
			},
			"storage_fault/torn/7",
			"Dropped data that a crash left incomplete",
			SatisfyAll(
				ContainSubstring("channel 7 without the data"),
				ContainSubstring("dropped 1 of 2 domain pointers"),
			),
		),
		Entry(
			"samples that the index has no stamps for",
			samplesDropped(7, 3),
			"storage_fault/samples_dropped/7",
			"Dropped samples that have no timestamps",
			SatisfyAll(
				ContainSubstring("samples of channel 7"),
				ContainSubstring("count 3"),
			),
		),
		Entry(
			"a data file that does not exist",
			cesium.ChannelError{
				Key: 7,
				Err: errors.Mark(
					errors.New("data file 2.domain does not exist"),
					cesium.ErrFileMissing,
				),
			},
			"storage_fault/missing_file/7",
			"Data file missing",
			SatisfyAll(
				ContainSubstring("part of the data of channel 7"),
				ContainSubstring("reads of the time ranges below fail"),
				ContainSubstring("a backup made after the last delete on this channel"),
				ContainSubstring("or delete those time ranges"),
				ContainSubstring("also restart the Core"),
				ContainSubstring("Then delete this status"),
				ContainSubstring("data file 2.domain does not exist"),
			),
		),
		Entry(
			"a failed truncation of a channel to its index",
			truncateFailed(7),
			"storage_fault/truncate/7",
			"Failed to truncate a channel to its index",
			SatisfyAll(
				ContainSubstring("cut channel 7 to the samples"),
				ContainSubstring("tries again at each start"),
				ContainSubstring("disk failed a copy"),
			),
		),
		Entry(
			"a failed place of the domains of a channel",
			errors.Mark(
				errors.Wrap(
					cesium.ChannelError{Key: 7, Err: errors.New("disk failed a read")},
					"failed to place the domains of a channel",
				),
				cesium.ErrPlaceFailed,
			),
			"storage_fault/place/7",
			"Failed to recover data that an old delete hid",
			SatisfyAll(
				ContainSubstring("read such data of channel 7"),
				ContainSubstring("tries again at each start"),
				ContainSubstring("then restart the Core"),
				ContainSubstring("disk failed a read"),
			),
		),
		Entry(
			"a failed sync of the storage log",
			errors.Wrap(cesium.ErrLogSyncFailed, "the log failed a sync"),
			"storage_fault/log_sync",
			"Failed to sync the storage log",
			SatisfyAll(
				ContainSubstring("Storage failed to sync its log"),
				ContainSubstring("until the next restart of the Core"),
				ContainSubstring("the log failed a sync"),
			),
		),
		Entry(
			"a part that a log switch cannot read",
			cesium.PartError{
				ID:        3,
				TimeRange: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
				Err:       errors.New("chunk at 4096 fails its check"),
			},
			"storage_fault/part/3",
			"Failed to read a storage part",
			SatisfyAll(
				ContainSubstring("The Core works"),
				ContainSubstring("could not read part 3"),
				ContainSubstring("from 1970-01-01T00:00:10Z to 1970-01-01T00:00:20Z"),
				ContainSubstring(
					"a channel with samples in or around the part can fail",
				),
				ContainSubstring("stay on disk"),
				ContainSubstring("Each log switch tries the part again"),
				ContainSubstring("Check the disk"),
				ContainSubstring("stop the Core and run `synnax repair`"),
				ContainSubstring("keeps each record of the part that reads"),
				ContainSubstring("lists the channels that can lack samples"),
				ContainSubstring("chunk at 4096 fails its check"),
			),
		),
		Entry(
			"a failed checkpoint of the storage log",
			checkpointFailed("disk failed a sync"),
			"storage_fault/checkpoint",
			"Checkpointing stopped",
			SatisfyAll(
				ContainSubstring("Storage failed to write a checkpoint of its log"),
				ContainSubstring(
					"Once the store holds 16 logs, the log stops switching, and "+
						"writes fail when that last log fills.",
				),
				ContainSubstring("Check the free space and the health of the disk"),
				ContainSubstring("that succeeds clears this status"),
				ContainSubstring("disk failed a sync"),
			),
		),
		Entry(
			"any other fault",
			errors.New("disk failed a write"),
			"storage_fault/other",
			"Storage fault",
			Equal("disk failed a write"),
		),
	)

	DescribeTable("Should raise a warning for each warning of a conversion", func(
		ctx SpecContext,
		err error,
		key, message string,
		description types.GomegaMatcher,
	) {
		reporter.Bind(store.db, store.statuses)
		reporter.Handle(err)
		Eventually(raised).WithArguments(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", message),
			HaveField("Description", description),
		))
	},
		Entry(
			"a conversion",
			errors.Mark(errors.New("converted"), storage.ErrConverted),
			"storage_fault/converted",
			"An undo loses the telemetry of the new storage layout",
			SatisfyAll(
				ContainSubstring("The next undo goes back to the old files"),
				ContainSubstring("loses the telemetry written after that update"),
				ContainSubstring("with the suffix .undone"),
				ContainSubstring("clears after the next update"),
			),
		),
		Entry(
			"old files that the conversion left unread",
			errors.Mark(
				errors.New("the conversion left these files unread: 1/index.domain "+
					"(channel 1, time range unknown)"),
				storage.ErrUnread,
			),
			"storage_fault/unread",
			"Skipped old telemetry files that could not be read",
			SatisfyAll(
				ContainSubstring("their samples are not in the new storage layout"),
				ContainSubstring("Keep the files to read them"),
				ContainSubstring("then delete this status"),
				ContainSubstring("1/index.domain (channel 1, time range unknown)"),
			),
		),
		Entry(
			"files that an undo moved aside",
			errors.Mark(
				errors.New("the names of the files that an undo moved aside end with "+
					".00000000000000ab.undone or .00000000000000cd.undone"),
				storage.ErrMovedAside,
			),
			"storage_fault/moved_aside",
			"Found telemetry files that an undo moved aside",
			SatisfyAll(
				ContainSubstring("no Core reads them"),
				ContainSubstring("and from each channel directory in it"),
				ContainSubstring("clears once they are gone"),
				ContainSubstring("end with .00000000000000ab.undone or "+
					".00000000000000cd.undone"),
			),
		),
	)
})

// truncateFailed returns the error that Cesium's Open hands to its error handler when
// it fails to truncate channel key to its index.
func truncateFailed(key cesium.ChannelKey) error {
	return errors.Mark(
		errors.Wrap(
			cesium.ChannelError{Key: key, Err: errors.New("disk failed a copy")},
			"failed to truncate a channel to the samples its index has stamps for",
		),
		cesium.ErrTruncateFailed,
	)
}

// checkpointFailed returns the error that Cesium hands to its error handler when a log
// switch fails to write its checkpoint for cause.
func checkpointFailed(cause string) error {
	return errors.Mark(
		errors.Wrap(errors.New(cause), "failed to write the head of log 2"),
		cesium.ErrCheckpointFailed,
	)
}

// cleanFailed returns the error that Cesium hands to its error handler when it fails to
// remove the file of a segment with no live data.
func cleanFailed() error {
	return errors.Mark(
		errors.Wrap(
			errors.New("disk failed a removal"),
			"failed to unlink the file of a dead segment",
		),
		cesium.ErrCleanFailed,
	)
}

// failingKV fails the commit of each transaction while fail is set, and counts the
// commits that it fails.
type failingKV struct {
	kv.DB
	fail   atomic.Bool
	failed atomic.Int32
}

func (f *failingKV) OpenTx() kv.Tx { return failingTx{Tx: f.DB.OpenTx(), kv: f} }

type failingTx struct {
	kv.Tx
	kv *failingKV
}

func (t failingTx) Commit(ctx context.Context, opts ...any) error {
	if t.kv.fail.Load() {
		t.kv.failed.Add(1)
		return errors.New("commit failed")
	}
	return t.Tx.Commit(ctx, opts...)
}

// samplesTakenBack returns the error of a take back of samples of the channel with key
// after a sync that failed with cause.
func samplesTakenBack(key cesium.ChannelKey, cause error) error {
	return cesium.ChannelError{
		Key: key,
		Err: errors.Mark(errors.Wrap(cause, "took back the samples"),
			cesium.ErrSamplesTakenBack),
	}
}

// samplesDropped returns the error of a drop of count samples of the channel with key.
func samplesDropped(key cesium.ChannelKey, count int) error {
	return cesium.ChannelError{
		Key: key,
		Err: errors.Wrapf(cesium.ErrSamplesDropped, "count %d", count),
	}
}
