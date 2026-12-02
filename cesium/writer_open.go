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
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/cesium/internal/virtual"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// WriterMode sets the operating mode of the writer, optionally enabling or disabling
// persistence and streaming.
type WriterMode uint8

func (mode WriterMode) persist() bool { return mode != WriterModeStreamOnly }

// Stream returns true if the current mode should stream data.
func (mode WriterMode) Stream() bool { return mode != WriterModePersistOnly }

const (
	WriterModePersistStream WriterMode = iota + 1
	// WriterModePersistOnly stores samples without streaming them. The writer holds
	// only the time it has committed and can write behind a live writer. It fails to
	// open when another writer holds its Start, and a commit fails when it reaches
	// another writer's claim. It ignores virtual channels.
	WriterModePersistOnly
	WriterModeStreamOnly
)

// WriterConfig sets the configuration used to open a new writer on the DB.
type WriterConfig struct {
	// EnableAutoCommit makes Write commit each index group right after it writes the
	// group.
	//
	// [OPTIONAL] - Defaults to false.
	EnableAutoCommit *bool
	// Channels sets the channels that the writer will write to. If a channel does not
	// exist, the writer fill fail to open.
	Channels []channel.Key
	// Start marks the start of the writer's claim. When Start is zero, the claim
	// starts at the time the writer opens. If a sample exists for any channel at
	// a non-zero Start, the writer fails to open. The domains of each index start at
	// the first timestamp written to that index, not at Start. The region moves back to
	// a domain that starts before it.
	//
	// A writer that writes data channels without their index needs a Start that is a
	// sample of that index.
	//
	// [OPTIONAL]
	Start telem.TimeStamp
	// Mode sets whether the writer persists its samples. A Writer never relays them to
	// streamers. With WriterModeStreamOnly a Writer does not persist, and only holds
	// its claim.
	//
	// [OPTIONAL] - Defaults to WriterModePersistStream.
	Mode WriterMode
	// Holder names the writer in the HeldError of a refusal that reaches its time
	// range. Cesium copies it into the refusal and never reads it.
	//
	// [OPTIONAL]
	Holder any
}

// commitsNeverPersist is the persist interval of the internal writers. Their commits
// never persist the index: Writer.Sync and Writer.Close do.
const commitsNeverPersist = telem.TimeSpanMax

var _ config.Config[WriterConfig] = WriterConfig{}

// Validate implements config.Config.
func (c WriterConfig) Validate() error {
	v := validate.New("cesium.writer_config")
	v.NotEmptySlice("channels", c.Channels)
	v.NotNil("enable_auto_commit", c.EnableAutoCommit)
	return v.Error()
}

// Override implements config.Config.
func (c WriterConfig) Override(other WriterConfig) WriterConfig {
	c.Start = override.Zero(c.Start, other.Start)
	c.Channels = override.Slice(c.Channels, other.Channels)
	c.Mode = override.Numeric(c.Mode, other.Mode)
	c.EnableAutoCommit = override.Nil(c.EnableAutoCommit, other.EnableAutoCommit)
	c.Holder = override.Nil(c.Holder, other.Holder)
	return c
}

func (c WriterConfig) unaryConfig() unary.WriterConfig {
	return unary.WriterConfig{
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: commitsNeverPersist,
		Start:                    c.Start,
		Persist:                  new(c.Mode.persist()),
		Bounded:                  new(!c.Mode.Stream()),
		Holder:                   c.Holder,
	}
}

// OpenWriter opens a Writer of cfgs. EnableAutoCommit defaults to false. It returns
// ErrDBClosed if db is closed.
func (db *DB) OpenWriter(
	ctx context.Context,
	cfgs ...WriterConfig,
) (w *Writer, err error) {
	db.guard.check()
	cfg, err := config.New(WriterConfig{
		Mode:             WriterModePersistStream,
		EnableAutoCommit: new(false),
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	cfg, dbs, err := db.channelDBsFor(cfg)
	if err != nil {
		return nil, err
	}
	var (
		domainWriters  = make(map[ChannelKey]*idxWriter)
		virtualWriters map[ChannelKey]*virtual.Writer
	)
	defer func() {
		if err != nil {
			err = closeWriters(err, domainWriters, virtualWriters)
		}
	}()

	// Two passes:
	//   Pass 1: Open virtual writers and index-channel writers.
	//   Pass 2: Open all non-index unary writers (both fixed-density and
	//     variable-length) and attach them to the appropriate idxWriter group.
	// Alignment is not decided here. Data channels resolve it from their index on every
	// write, so a writer that joins an existing claim cannot end up in a different
	// alignment space than the index it is being written against.
	virtualWriters, err = openIndexWriters(ctx, dbs, cfg, domainWriters)
	if err != nil {
		return nil, err
	}
	if err = openDataWriters(ctx, dbs, cfg, domainWriters); err != nil {
		return nil, err
	}
	return assembleWriter(cfg, domainWriters, virtualWriters, &db.guard), nil
}

// assembleWriter returns a Writer of cfg over the opened writers.
func assembleWriter(
	cfg WriterConfig,
	domainWriters map[ChannelKey]*idxWriter,
	virtualWriters map[ChannelKey]*virtual.Writer,
	guard *skipGuard,
) *Writer {
	w := &Writer{
		internal: slices.SortedFunc(
			maps.Values(domainWriters),
			func(a, b *idxWriter) int { return cmp.Compare(a.idx.ch.Key, b.idx.ch.Key) },
		),
		virtual:    &virtualWriter{internal: virtualWriters},
		autoCommit: *cfg.EnableAutoCommit,
		guard:      guard,
	}
	if invariants.Enabled {
		w.guarded = w.callSkip
	}
	return w
}

// channelDBsFor returns cfg, and the DBs of its channels and of their indexes. Writers
// open on these copies with db.mu unlocked, because an open can block on the file
// system. It returns ErrDBClosed if db is closed.
func (db *DB) channelDBsFor(cfg WriterConfig) (WriterConfig, channelDBs, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed.Load() {
		return WriterConfig{}, channelDBs{}, ErrDBClosed
	}
	dbs := channelDBs{
		unary:   make(map[ChannelKey]unary.DB, len(cfg.Channels)),
		virtual: make(map[ChannelKey]virtual.DB),
	}
	for _, key := range cfg.Channels {
		if v, ok := db.mu.dbs.virtual[key]; ok {
			dbs.virtual[key] = v
			continue
		}
		u, ok := db.mu.dbs.unary[key]
		if !ok {
			return WriterConfig{}, channelDBs{}, channel.Wrap(key, channel.ErrNotFound)
		}
		dbs.unary[key] = u
		if idx := u.Channel().Index; idx != 0 {
			if dbs.unary[idx], ok = db.mu.dbs.unary[idx]; !ok {
				err := channel.Wrap(idx, channel.ErrNotFound)
				return WriterConfig{}, channelDBs{}, err
			}
		}
	}
	return cfg, dbs, nil
}

// closeWriters closes the given writers and returns err combined with any errors from
// closing them.
func closeWriters(
	err error,
	domainWriters map[ChannelKey]*idxWriter,
	virtualWriters map[ChannelKey]*virtual.Writer,
) error {
	for _, idx := range domainWriters {
		err = errors.Combine(idx.Close(), err)
	}
	for _, vw := range virtualWriters {
		err = errors.Combine(vw.Close(), err)
	}
	return err
}

// openIndexWriters opens a writer for each virtual and index channel in cfg, adding
// the index writers to domainWriters. It returns the virtual writers, including those
// opened before an error.
func openIndexWriters(
	ctx context.Context,
	dbs channelDBs,
	cfg WriterConfig,
	domainWriters map[ChannelKey]*idxWriter,
) (virtualWriters map[ChannelKey]*virtual.Writer, err error) {
	for i, key := range cfg.Channels {
		u, isUnary := dbs.unary[key]
		v, isVirtual := dbs.virtual[key]
		if isUnary && !u.Channel().IsIndex {
			continue
		}
		if isVirtual && !cfg.Mode.Stream() {
			continue
		}
		if isVirtual {
			vW, err := v.OpenWriter(ctx, virtual.WriterConfig{Start: cfg.Start})
			if err != nil {
				return virtualWriters, err
			}
			if virtualWriters == nil {
				virtualWriters = make(map[ChannelKey]*virtual.Writer)
			}
			virtualWriters[key] = vW
			continue
		}
		idxW, err := openIndexWriter(ctx, cfg, &u, i)
		if err != nil {
			return virtualWriters, err
		}
		domainWriters[u.Channel().Index] = idxW
	}
	return virtualWriters, nil
}

// openIndexWriter opens the writer for the index channel u at position i of cfg.
func openIndexWriter(
	ctx context.Context,
	cfg WriterConfig,
	u *unary.DB,
	i int,
) (*idxWriter, error) {
	uW, err := u.OpenWriter(ctx, cfg.unaryConfig())
	if err != nil {
		return nil, err
	}
	idxW := openDomainIdxWriter(*u, cfg)
	idxW.writingToIdx = true
	idxW.internal[cfg.Channels[i]] = &unaryWriterState{Writer: *uW}
	return idxW, nil
}

// openDataWriters opens a writer for each non-index unary channel in cfg and attaches
// it to the idxWriter of its index, opening that idxWriter when domainWriters lacks it.
func openDataWriters(
	ctx context.Context,
	dbs channelDBs,
	cfg WriterConfig,
	domainWriters map[ChannelKey]*idxWriter,
) error {
	for _, key := range cfg.Channels {
		u, ok := dbs.unary[key]
		if !ok || u.Channel().IsIndex || u.Channel().Index == 0 {
			continue
		}
		idxKey := u.Channel().Index
		idxW, ok := domainWriters[idxKey]
		if !ok {
			var err error
			idxW, err = openDataOnlyIdxWriter(cfg, dbs.unary[idxKey], u.Channel())
			if err != nil {
				return err
			}
			domainWriters[idxKey] = idxW
		}
		uW, err := u.OpenWriter(ctx, cfg.unaryConfig())
		if err != nil {
			return err
		}
		idxW.internal[key] = &unaryWriterState{Writer: *uW}
	}
	return nil
}

// openDataOnlyIdxWriter opens an idxWriter for the index of the data channel ch when
// the writer does not write that index. The index's DB stays open until the idxWriter
// closes.
func openDataOnlyIdxWriter(
	cfg WriterConfig,
	idx unary.DB,
	ch channel.Channel,
) (*idxWriter, error) {
	idxW := openDomainIdxWriter(idx, cfg)
	if cfg.Start.IsZero() {
		return nil, channel.Wrap(ch.Key, errors.Wrap(
			channel.Wrap(idxW.idx.ch.Key, errors.Wrap(
				validate.ErrValidation,
				"index not written",
			)),
			"writer needs a start to write the channel without its index",
		))
	}
	idxW.writingToIdx = false
	var err error
	if idxW.idx.release, err = idx.Retain(); err != nil {
		return nil, err
	}
	return idxW, nil
}

func openDomainIdxWriter(u unary.DB, cfg WriterConfig) *idxWriter {
	w := &idxWriter{internal: make(map[ChannelKey]*unaryWriterState)}
	w.idx.ch = u.Channel()
	w.idx.Domain = u.Index()
	w.idx.db = &u
	w.idx.highWaterMark = cfg.Start
	w.writingToIdx = false
	w.start = cfg.Start
	w.lastCommitEnd = cfg.Start
	return w
}
