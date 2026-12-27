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
	jsonv2 "encoding/json/v2"
	"math/rand/v2"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type Option func(*options)

// defaultChunkSize keeps a chunk of a fixed-span read at about 64 MB of 8-byte samples.
const defaultChunkSize = 1 << 23

type options struct {
	alamos.Instrumentation
	fs        xfs.FS
	metaCodec encoding.Codec
	dirname   string
	gcCfg     GCConfig
	fileSize  telem.Size
	chunkSize int64
	// errorHandler receives each error that no call returns.
	errorHandler func(error)
	// clearHandler receives the marker of each kind of fault that cleared.
	clearHandler func(error)
	// logFileSize is the size of each new log file.
	logFileSize int64
	// logDeleteReserve is the delete reserve of each log file.
	logDeleteReserve int64
	// partSize is the size of the sealed segment records in a head at which a switch
	// moves them to a part, or zero for the default of the checkpoint owner.
	partSize int64
	clock    xtime.Clock
	random   rand.Source
	executor func(f func())
	// steps runs each step of the owners of the DB. It is nil without WithExecutor, so
	// that each owner runs its steps on its own goroutine.
	steps func(f func())
	// clockKeys returns new clock keys. It is nil without WithClockKeys.
	clockKeys func(ctx context.Context, n int) ([]ChannelKey, error)
	// identity is the database identity that the caller holds, or 0 when it holds none.
	identity uint64
	// identityStore has the caller store the identity that Open draws.
	identityStore func(id uint64) error
	// conversionProgress receives the progress of a conversion of the old layout. It is
	// nil without WithConversionProgress.
	conversionProgress func(done, total int) error
	// version0Room returns the free space that a copy of an old data file may use. It
	// is nil without WithVersion0Rewritable.
	version0Room func() telem.Size
	// readsChecked makes each data read of the pointer log check its blocks.
	readsChecked bool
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

// newMetaCodec returns the default codec of channel metadata. It matches object names
// case-insensitively because databases written before Channel.Virtual and
// Channel.Concurrency carried json tags stored them under their Go field names.
func newMetaCodec() encoding.Codec {
	return json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true))
}

// maxSegmentSize is the largest file size cap. A segment holds at most 4 GiB. One of a
// type with keyframes can reach twice the cap, and a commit can take a segment past
// that.
const maxSegmentSize = 1 << 30

func mergeAndValidateOptions(o *options) error {
	o.metaCodec = override.Nil[encoding.Codec](newMetaCodec(), o.metaCodec)
	o.fs = override.Nil(xfs.Default, o.fs)
	o.clock = override.Nil(xtime.Real, o.clock)
	if o.random == nil {
		var entropy [16]byte
		if _, err := crand.Read(entropy[:]); err != nil {
			return err
		}
		o.random = rand.NewPCG(
			binary.LittleEndian.Uint64(entropy[:8]),
			binary.LittleEndian.Uint64(entropy[8:]),
		)
	}
	o.steps = o.executor
	if o.executor == nil {
		o.executor = func(f func()) { go f() }
	}
	if o.identityStore == nil {
		o.identityStore = func(uint64) error { return nil }
	}
	if err := mergeLogSizes(o); err != nil {
		return err
	}
	gcCfg := GCConfig{
		TryInterval: 30 * time.Second,
		Threshold:   0.2,
		Rate:        16 << 20,
	}.Override(o.gcCfg)
	if err := gcCfg.Validate(); err != nil {
		return err
	}
	o.gcCfg = gcCfg
	o.fileSize = override.Numeric(1*telem.Gigabyte, o.fileSize)
	if o.fileSize > maxSegmentSize {
		return errors.Wrapf(
			validate.ErrValidation,
			"file size cap %d is above the limit of %d bytes",
			o.fileSize,
			maxSegmentSize,
		)
	}
	if o.errorHandler == nil {
		o.errorHandler = func(err error) {
			o.L.Error("cesium background error", zap.Error(err))
		}
	}
	if o.clearHandler == nil {
		o.clearHandler = func(error) {}
	}
	v := validate.New()
	v.Positive("chunk_size", o.chunkSize)
	v.GreaterThanEq("part_size", o.partSize, 0)
	return v.Error()
}

// mergeLogSizes sets the defaults of the log file size and delete reserve of o, and
// validates them.
func mergeLogSizes(o *options) error {
	o.logFileSize = override.Numeric(int64(log.FileSize), o.logFileSize)
	o.logDeleteReserve = override.Numeric(
		int64(log.DeleteReserve),
		o.logDeleteReserve,
	)
	if o.logDeleteReserve < log.MinDeleteReserve ||
		o.logDeleteReserve > log.MaxDeleteReserve ||
		o.logDeleteReserve%log.BlockSize != 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"log delete reserve %d is not a whole number of %d-byte blocks from %d "+
				"to %d bytes",
			o.logDeleteReserve,
			log.BlockSize,
			log.MinDeleteReserve,
			log.MaxDeleteReserve,
		)
	}
	least := log.MinFileSizeAt(o.logDeleteReserve)
	if o.logFileSize < least || o.logFileSize%log.BlockSize != 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"log file size %d is not a whole number of %d-byte blocks of at least %d "+
				"bytes",
			o.logFileSize,
			log.BlockSize,
			least,
		)
	}
	return nil
}

// WithFS sets the file system that Cesium will use to store data. This defaults to the
// OS file system.
func WithFS(fs xfs.FS) Option { return func(o *options) { o.fs = fs } }

// WithClock sets the clock that Cesium reads the time from. It must be monotonic. This
// defaults to the system clock.
func WithClock(clock xtime.Clock) Option { return func(o *options) { o.clock = clock } }

// WithRandom sets the source of every random choice of the DB, such as its identity.
// This defaults to a source that starts from random bytes of the operating system.
func WithRandom(src rand.Source) Option { return func(o *options) { o.random = src } }

// WithExecutor sets the executor that runs each step of the owners of the DB and each
// sync of its segment files. It must run every function it gets, and no function may
// wait for another that it runs. Without it, each owner runs its steps on its own
// goroutine, and each other function runs on a new goroutine.
func WithExecutor(exec func(f func())) Option {
	return func(o *options) { o.executor = exec }
}

// WithIdentity sets the database identity that the caller holds, which
// WithIdentityStore or DB.Identity gave it at an earlier Open, or 0 when it holds none.
// Open refuses with ErrIdentity a root whose newest head names another database.
func WithIdentity(id uint64) Option { return func(o *options) { o.identity = id } }

// WithIdentityStore sets the function that stores the database identity for the caller.
// An Open that makes a database or converts the old layout calls it with the identity
// that it drew, before the first head names that identity. store must make the identity
// durable before it returns, so that a stop at any point leaves an identity that the
// next Open accepts. Open fails with the error of store. By default, Open stores
// nothing, and the caller reads DB.Identity.
func WithIdentityStore(store func(id uint64) error) Option {
	return func(o *options) { o.identityStore = store }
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
func WithReadsChecked() Option { return func(o *options) { o.readsChecked = true } }

// WithVersion0Rewritable lets the garbage collection copy each data file of the old
// layout into the files of new data, then remove it. A delete from an old data file
// then frees space, as one from new data does. UndoPointerLog no longer gives the
// samples of a removed file back, so set it only once no undo to the old layout can
// come. A copy that frees nothing starts only when it fits in the size that room
// returns, which must return at once. Without the option, an old data file goes only
// once a delete leaves it with no sample.
func WithVersion0Rewritable(room func() telem.Size) Option {
	return func(o *options) { o.version0Room = room }
}

// WithGCConfig sets the garbage collection configuration for the DB. See the GCConfig
// struct for more details.
func WithGCConfig(gcCfg GCConfig) Option { return func(o *options) { o.gcCfg = gcCfg } }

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
	return func(o *options) { o.fileSize = size }
}

// WithErrorHandler sets the handler of the errors that no call returns, such as a
// skipped channel directory, a failed removal, or a storage fault of the pointer log
// that the DB survives. Open, writers, and background routines call it, so it must not
// block or call into the DB. Defaults to logging the error.
func WithErrorHandler(h func(error)) Option {
	return func(o *options) { o.errorHandler = h }
}

// WithClearHandler sets the handler of the faults of the error handler that cleared. It
// gets the marker of the kind of fault: ErrCheckpointFailed when a log switch writes a
// checkpoint after one failed, and at the first checkpoint after Open, since one may
// have failed before it. Background routines call it, so it must not block or call into
// the DB. Defaults to none.
func WithClearHandler(h func(error)) Option {
	return func(o *options) { o.clearHandler = h }
}

// WithLogFileSize sets the size of each new log file, a whole number of 4 KiB blocks of
// at least 8 times the log delete reserve. Defaults to 64 MiB.
func WithLogFileSize(size telem.Size) Option {
	return func(o *options) { o.logFileSize = int64(size) }
}

// WithLogDeleteReserve sets the space at the end of each log file that only deletes,
// Restarts, and take-back Seals may use, a whole number of 4 KiB blocks from 64 KiB to
// 1 GiB. The smallest log file is 8 times it, and a writer signals SyncDue once its
// records pass 4 times it, up to 4 MiB. A live log smaller than 8 times the reserve
// does not open. Reserves under 1 MiB are for tests: the take-back of a writer of about
// 2,000 or more channels may not fit in 64 KiB. Defaults to 1 MiB.
func WithLogDeleteReserve(size telem.Size) Option {
	return func(o *options) { o.logDeleteReserve = int64(size) }
}

// WithPartSize sets the size of the sealed segment records in a head of the pointer log
// layout at which a switch of the log moves them to a part. Defaults to 8 MiB.
func WithPartSize(size telem.Size) Option {
	return func(o *options) { o.partSize = int64(size) }
}

// WithChunkSize sets the most samples, summed over an iterator's channels, that one
// chunk of a fixed-span Next or Prev holds. The samples of variable types in a chunk of
// any span also take at most 8 bytes for each sample of size, so 64 MiB by default. A
// run of equal timestamps can exceed both, and one large sample the bytes. Defaults to
// 8,388,608 samples. IteratorConfig.AutoChunkSize sets the chunk size of an automatic
// span, per channel.
func WithChunkSize(size int64) Option {
	return func(o *options) { o.chunkSize = size }
}
