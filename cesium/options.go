// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type Option func(*options)

// defaultChunkSize keeps a chunk at about 64 MiB of 8-byte samples.
const defaultChunkSize = 1 << 23

type options struct {
	store.EngineConfig
	dirname   string
	gcCfg     rewrite.GCConfig
	chunkSize int64
	// room returns the free space that a rewrite may use. It is nil without
	// WithRewriteRoom.
	room func() telem.Size
	// clockKeys returns new clock keys. It is nil without WithClockKeys.
	clockKeys func(ctx context.Context, n int) ([]ChannelKey, error)
	// conversionProgress receives the progress of a conversion of the old layout. It is
	// nil without WithConversionProgress.
	conversionProgress func(done, total int) error
}

func (o *options) Report() alamos.Report { return alamos.Report{"dirname": o.dirname} }

func newOptions(dirname string, opts ...Option) (*options, error) {
	o := &options{
		dirname:   dirname,
		chunkSize: defaultChunkSize,
	}
	for _, opt := range opts {
		opt(o)
	}
	if err := mergeAndValidateOptions(o); err != nil {
		return nil, err
	}
	return o, nil
}

// maxSegmentSize is the largest file size cap. A segment holds at most 4 GiB. One of a
// type with keyframes can reach twice the cap, and a commit can take a segment past
// that.
const maxSegmentSize = 1 << 30

func mergeAndValidateOptions(o *options) error {
	o.MetaCodec = override.Nil[encoding.Codec](recovery.NewMetaCodec(), o.MetaCodec)
	o.FS = override.Nil(xfs.Default, o.FS)
	o.Clock = override.Nil(xtime.Real, o.Clock)
	if o.Random == nil {
		var entropy [16]byte
		if _, err := crand.Read(entropy[:]); err != nil {
			return err
		}
		o.Random = rand.NewPCG(
			binary.LittleEndian.Uint64(entropy[:8]),
			binary.LittleEndian.Uint64(entropy[8:]),
		)
	}
	o.Steps = o.Executor
	if o.Executor == nil {
		o.Executor = func(f func()) { go f() }
	}
	if o.IdentityStore == nil {
		o.IdentityStore = func(uint64) error { return nil }
	}
	if err := mergeLogSizes(o); err != nil {
		return err
	}
	gcCfg := rewrite.GCConfig{
		TryInterval:      30 * time.Second,
		Threshold:        0.2,
		Rate:             16 << 20,
		Waiting:          16 << 20,
		EncodingDisabled: new(false),
	}.Override(o.gcCfg)
	gcCfg.MaxRate = override.Numeric(
		min(gcCfg.Rate, math.MaxInt64/4)*4,
		gcCfg.MaxRate,
	)
	if err := gcCfg.Validate(); err != nil {
		return err
	}
	gcCfg.Rate = min(gcCfg.Rate, gcCfg.MaxRate)
	o.gcCfg, o.Threshold = gcCfg, gcCfg.Threshold
	o.FileSize = override.Numeric(1*telem.Gigabyte, o.FileSize)
	if o.FileSize > maxSegmentSize {
		return errors.Wrapf(
			validate.ErrValidation,
			"file size cap %d is above the limit of %d bytes",
			o.FileSize,
			maxSegmentSize,
		)
	}
	if o.ErrorHandler == nil {
		o.ErrorHandler = func(err error) {
			o.L.Error("cesium background error", zap.Error(err))
		}
	}
	if o.ClearHandler == nil {
		o.ClearHandler = func(error) {}
	}
	v := validate.New()
	v.Positive("chunk_size", o.chunkSize)
	v.GreaterThanEq("part_size", o.PartSize, 0)
	return v.Error()
}

// mergeLogSizes sets the defaults of the log file size and delete reserve of o, and
// validates them.
func mergeLogSizes(o *options) error {
	o.LogFileSize = override.Numeric(int64(log.FileSize), o.LogFileSize)
	o.LogDeleteReserve = override.Numeric(
		int64(log.DeleteReserve),
		o.LogDeleteReserve,
	)
	if o.LogDeleteReserve < log.MinDeleteReserve ||
		o.LogDeleteReserve > log.MaxDeleteReserve ||
		o.LogDeleteReserve%log.BlockSize != 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"log delete reserve %d is not a whole number of %d-byte blocks from %d "+
				"to %d bytes",
			o.LogDeleteReserve,
			log.BlockSize,
			log.MinDeleteReserve,
			log.MaxDeleteReserve,
		)
	}
	least := log.MinFileSizeAt(o.LogDeleteReserve)
	if o.LogFileSize < least || o.LogFileSize%log.BlockSize != 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"log file size %d is not a whole number of %d-byte blocks of at least %d "+
				"bytes",
			o.LogFileSize,
			log.BlockSize,
			least,
		)
	}
	return nil
}

// WithFS sets the file system that Cesium will use to store data. This defaults to the
// OS file system.
func WithFS(fs xfs.FS) Option { return func(o *options) { o.FS = fs } }

// WithClock sets the clock that Cesium reads the time from. It must be monotonic. This
// defaults to the system clock.
func WithClock(clock xtime.Clock) Option { return func(o *options) { o.Clock = clock } }

// WithRandom sets the source of every random choice of the DB, such as its identity.
// This defaults to a source that starts from random bytes of the operating system.
func WithRandom(src rand.Source) Option { return func(o *options) { o.Random = src } }

// WithExecutor sets the executor that runs each step of the owners of the DB and each
// sync of its segment files. It must run every function it gets, and no function may
// wait for another that it runs. Without it, each owner runs its steps on its own
// goroutine, and each other function runs on a new goroutine.
func WithExecutor(exec func(f func())) Option {
	return func(o *options) { o.Executor = exec }
}

// WithIdentity sets the database identity that the caller holds, which
// WithIdentityStore or DB.Identity gave it at an earlier Open, or 0 when it holds none.
// Open refuses with ErrIdentity a root whose newest head names another database.
func WithIdentity(id uint64) Option { return func(o *options) { o.Identity = id } }

// WithIdentityStore sets the function that stores the database identity for the caller.
// An Open that makes a database or converts the old layout calls it with the identity
// that it drew, before the first head names that identity. store must make the identity
// durable before it returns, so that a stop at any point leaves an identity that the
// next Open accepts. Open fails with the error of store. By default, Open stores
// nothing, and the caller reads DB.Identity.
func WithIdentityStore(store func(id uint64) error) Option {
	return func(o *options) { o.IdentityStore = store }
}

// WithConversionProgress sets the function that receives the progress of an Open that
// converts the old layout: the count of channels done, and their total. Open calls it
// first with done at 0, then after each channel, and never twice at once. The count can
// start at 0 again. An error of progress ends the conversion, and Open returns it. An
// Open that converts nothing does not call it.
func WithConversionProgress(progress func(done, total int) error) Option {
	return func(o *options) { o.conversionProgress = progress }
}

// WithClockKeys sets take as the source of new clock keys. OpenWriter calls it with the
// number of groups that need a new clock, and returns its error. Each key that take
// returns must name no channel and no other clock. Without the option, an open that
// needs a new clock fails.
func WithClockKeys(
	take func(ctx context.Context, n int) ([]ChannelKey, error),
) Option {
	return func(o *options) { o.clockKeys = take }
}

// WithReadsChecked makes each data read of the pointer log check every block that it
// reads against the checksum that the write stored, and refuse a block that fails two
// reads. The readers of the DB share a cache of up to 64 MiB of checked blocks, so a
// point read in a cached block reads and checks nothing again. Without it, a data read
// reads only the bytes it needs, checks nothing, and uses no cache.
func WithReadsChecked() Option { return func(o *options) { o.ReadsChecked = true } }

// WithVersion0Rewritable lets the garbage collection copy each data file of the old
// layout into the files of new data, then remove it. A delete from an old data file
// then frees space, as one from new data does. UndoPointerLog no longer gives the
// samples of a removed file back, so set it only once no undo to the old layout can
// come. Without the option, an old data file goes only once a delete leaves it with no
// sample.
func WithVersion0Rewritable() Option {
	return func(o *options) { o.Version0Rewritable = true }
}

// WithRewriteRoom sets the free space of the disk that the garbage collection may use.
// It encodes a sealed segment, or copies an old data file with few deleted samples,
// only when the result fits in the size that room returns. room must return at once.
// Without the option, each of them has room.
func WithRewriteRoom(room func() telem.Size) Option {
	return func(o *options) { o.room = room }
}

// WithGCConfig sets each field of the garbage collection configuration that gcCfg sets.
// See rewrite.GCConfig for more details.
func WithGCConfig(
	gcCfg rewrite.GCConfig,
) Option {
	return func(o *options) { o.gcCfg = o.gcCfg.Override(gcCfg) }
}

// WithEncodingDisabled leaves the samples of new data as they are, instead of encoding
// them in less space once their segment file is full. Encoded data still reads. A later
// open without the option encodes what this one left. What waits past the limit of
// rewrite.GCConfig.Waiting stays as it is for good.
func WithEncodingDisabled() Option {
	return WithGCConfig(rewrite.GCConfig{EncodingDisabled: new(true)})
}

// WithMaxRewriteRate sets the most bytes a second that the garbage collection reads. It
// writes no more than it reads. Without the option, it is 4 times the Rate of
// rewrite.GCConfig.
func WithMaxRewriteRate(rate telem.Size) Option {
	return WithGCConfig(rewrite.GCConfig{MaxRate: rate})
}

// WithInstrumentation sets the instrumentation the DB will use for logging, tracing,
// etc. Defaults to noop instrumentation.
func WithInstrumentation(i alamos.Instrumentation) Option {
	return func(o *options) { o.Instrumentation = i }
}

// WithFileSizeCap sets the size of a file of a channel at which the DB starts another.
// A commit seals each segment that reached the cap. A segment of a type with keyframes
// goes on up to the next keyframe, or to twice the cap. Open refuses a cap above 1 GiB.
// Defaults to 1 GB.
func WithFileSizeCap(size telem.Size) Option {
	return func(o *options) { o.FileSize = size }
}

// WithErrorHandler sets the handler of the errors that no call returns, such as a
// skipped channel directory, a failed removal, or a storage fault of the pointer log
// that the DB survives. Open, writers, and background routines call it, so it must not
// block or call into the DB. Defaults to logging the error.
func WithErrorHandler(h func(error)) Option {
	return func(o *options) { o.ErrorHandler = h }
}

// WithClearHandler sets the handler of the faults of the error handler that cleared. It
// gets the marker of the kind of fault: ErrCheckpointFailed when a log switch writes a
// checkpoint after one failed, and at the first checkpoint after Open, since one may
// have failed before it. Background routines call it, so it must not block or call into
// the DB. Defaults to none.
func WithClearHandler(h func(error)) Option {
	return func(o *options) { o.ClearHandler = h }
}

// WithLogFileSize sets the size of each new log file, a whole number of 4 KiB blocks of
// at least 8 times the log delete reserve. Defaults to 64 MiB.
func WithLogFileSize(size telem.Size) Option {
	return func(o *options) { o.LogFileSize = int64(size) }
}

// WithLogDeleteReserve sets the space at the end of each log file that only deletes,
// Restarts, and take-back Seals may use, a whole number of 4 KiB blocks from 64 KiB to
// 1 GiB. The smallest log file is 8 times it, and a writer signals SyncDue once its
// records pass 4 times it, up to 4 MiB. A live log smaller than 8 times the reserve
// does not open. Reserves under 1 MiB are for tests: the take-back of a writer of about
// 2,000 or more channels may not fit in 64 KiB. Defaults to 1 MiB.
func WithLogDeleteReserve(size telem.Size) Option {
	return func(o *options) { o.LogDeleteReserve = int64(size) }
}

// WithPartSize sets the size of the sealed segment records in a head of the pointer log
// layout at which a switch of the log moves them to a part. Defaults to 8 MiB.
func WithPartSize(size telem.Size) Option {
	return func(o *options) { o.PartSize = int64(size) }
}

// WithChunkSize sets the most samples, summed over an iterator's channels, that one
// chunk of a fixed-span Next or Prev holds. The samples of variable types in a chunk of
// any span, and those of fixed types in a chunk of an automatic span, also take at most
// 8 bytes for each sample of size, so 64 MiB by default. In an automatic span with
// both, the fixed types take at most half of that. The timestamps that come with the
// samples do not count, and take at most as much as the limit of the fixed types in an
// automatic span. A run of equal timestamps can exceed each limit, and one large sample
// the bytes. Defaults to 8,388,608 samples. IteratorConfig.AutoChunkSize also limits an
// automatic span, per channel. A read with a limit reduction counts the points of fixed
// types against AutoChunkSize alone.
func WithChunkSize(size int64) Option {
	return func(o *options) { o.chunkSize = size }
}
