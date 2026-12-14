// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"context"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Config is the configuration for opening a DB.
type Config struct {
	alamos.Instrumentation
	// FS is the filesystem that the DB will use to store its data. DB will write to the
	// root of the filesystem, so this should probably be a subdirectory. DB should have
	// exclusive access, and it should be empty when the DB is first opened.
	//
	// [REQUIRED]
	FS fs.FS
	// Channel is the channel that the database stores data for, as its metadata file
	// holds it. It must not be virtual, since a virtual channel has no storage.
	//
	// [REQUIRED]
	Channel channel.Channel
	// FileSize is the maximum size, in bytes, of a file that a writer opens on. A file
	// can grow past this size. With frequent commits, it grows past it by little.
	//
	// [OPTIONAL] Default: 1GB
	FileSize telem.Size
	// GCThreshold is the minimum tombstone proportion of the FileSize to trigger a GC.
	// Must be in (0, 1]. A value of 0 has no effect, because 0 selects the default. For
	// a very low threshold, use a small number greater than 0.
	//
	// [OPTIONAL] Default: 0.2
	GCThreshold float32
	// OnHistoryChange receives the time range of each write before the channel's newest
	// data, after the index releases its lock. A delete returns its range and the
	// changes of the commits that it reveals instead.
	//
	// [OPTIONAL]
	OnHistoryChange func(context.Context, telem.TimeRange)
	// ErrorHandler receives each error that Open or a writer survives and does not
	// return, such as samples that a writer drops. See domain.Config.ErrorHandler.
	//
	// [OPTIONAL] Default: logs the error as a warning.
	ErrorHandler func(error)
	// Clock is the time of a writer that opens with no start, and times the
	// AutoIndexPersistInterval of each writer. See domain.Config.Clock.
	//
	// [OPTIONAL] Default: xtime.Real
	Clock xtime.Clock
}

var _ config.Config[Config] = Config{}

// Validate implements config.Config.
func (cfg Config) Validate() error {
	v := validate.New("cesium.unary")
	v.NotNil("fs", cfg.FS)
	v.Ternary("channel", cfg.Channel.Virtual, "must not be virtual")
	return v.Error()
}

// Override implements config.Config.
func (cfg Config) Override(other Config) Config {
	cfg.FS = override.Nil(cfg.FS, other.FS)
	if cfg.Channel.Key == 0 {
		cfg.Channel = other.Channel
	}
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	cfg.FileSize = override.Numeric(cfg.FileSize, other.FileSize)
	cfg.GCThreshold = override.Numeric(cfg.GCThreshold, other.GCThreshold)
	cfg.OnHistoryChange = override.Nil(cfg.OnHistoryChange, other.OnHistoryChange)
	cfg.ErrorHandler = override.Nil(cfg.ErrorHandler, other.ErrorHandler)
	cfg.Clock = override.Nil(cfg.Clock, other.Clock)
	return cfg
}

func Open(ctx context.Context, configs ...Config) (*DB, error) {
	cfg, err := config.New(Config{
		FileSize:    1 * telem.Gigabyte,
		GCThreshold: 0.2,
		Clock:       xtime.Real,
	}, configs...)
	if err != nil {
		return nil, err
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = func(err error) {
			cfg.L.Warn("channel storage error", zap.Error(err))
		}
	}
	wrapError := channel.NewErrorWrapper(cfg.Channel)
	domainDB, err := domain.Open(domain.Config{
		FS:              cfg.FS,
		Instrumentation: cfg.Instrumentation,
		FileSize:        cfg.FileSize,
		GCThreshold:     cfg.GCThreshold,
		OnHistoryChange: cfg.OnHistoryChange,
		OnFileMissing: func(name string) {
			cfg.L.Warn(
				"wrote the index of a channel with a data file that does not exist",
				zap.Stringer("channel", cfg.Channel),
				zap.String("file", name),
			)
		},
		ErrorHandler: cfg.ErrorHandler,
		Clock:        cfg.Clock,
	})
	if err != nil {
		return nil, err
	}
	db := &DB{
		cfg:              cfg,
		domain:           domainDB,
		claims:           &claim.Set[*sharedWriter]{},
		wrapError:        wrapError,
		closed:           &atomic.Bool{},
		leadingAlignment: telem.NewAlignmentCounter(telem.LeadingDomain),
		resolver: newOffsetResolver(
			cfg.Channel.DataType,
			cfg.Instrumentation,
			domainDB,
		),
	}
	if cfg.Channel.IsIndex {
		db.idx = &index.Domain{
			DB:              domainDB,
			Instrumentation: cfg.Instrumentation,
			Channel:         cfg.Channel,
		}
	}
	return db, nil
}
