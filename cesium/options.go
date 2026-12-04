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
	jsonv2 "encoding/json/v2"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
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
	// restartInterval is how long the garbage collector waits before it restarts after
	// a panic.
	restartInterval time.Duration
	// errorHandler receives each error that no call returns.
	errorHandler func(error)
}

func (o *options) Report() alamos.Report { return alamos.Report{"dirname": o.dirname} }

func newOptions(dirname string, opts ...Option) (*options, error) {
	o := &options{
		dirname:         dirname,
		chunkSize:       defaultChunkSize,
		restartInterval: time.Second,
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

func mergeAndValidateOptions(o *options) error {
	o.metaCodec = override.Nil[encoding.Codec](newMetaCodec(), o.metaCodec)
	o.fs = override.Nil(xfs.Default, o.fs)
	gcCfg := GCConfig{
		MaxGoroutine: 10,
		TryInterval:  30 * time.Second,
		Threshold:    0.2,
	}.Override(o.gcCfg)
	if err := gcCfg.Validate(); err != nil {
		return err
	}
	o.gcCfg = gcCfg
	o.fileSize = override.Numeric(1*telem.Gigabyte, o.fileSize)
	if o.errorHandler == nil {
		o.errorHandler = func(err error) {
			o.L.Error("cesium background error", zap.Error(err))
		}
	}
	v := validate.New("cesium.options")
	v.Positive("chunk_size", o.chunkSize)
	return v.Error()
}

// WithFS sets the file system that Cesium will use to store data. This defaults to the
// OS file system.
func WithFS(fs xfs.FS) Option { return func(o *options) { o.fs = fs } }

// WithGCConfig sets the garbage collection configuration for the DB. See the GCConfig
// struct for more details.
func WithGCConfig(gcCfg GCConfig) Option { return func(o *options) { o.gcCfg = gcCfg } }

// WithInstrumentation sets the instrumentation the DB will use for logging, tracing,
// etc. Defaults to noop instrumentation.
func WithInstrumentation(i alamos.Instrumentation) Option {
	return func(o *options) { o.Instrumentation = i }
}

// WithFileSizeCap sets the FileSize parameter of the database. FileSize is the maximum
// size, in bytes, for a writer to be created on a file. Note while that a file's size
// may still exceed this value, it is not likely to exceed by much with frequent
// commits. Defaults to 1GB.
func WithFileSizeCap(size telem.Size) Option {
	return func(o *options) { o.fileSize = size }
}

// WithErrorHandler sets the handler of the errors that Open and the removals of deleted
// channels cannot return, such as a skipped channel directory or a failed removal. Open
// and background routines call it, so it must not call into the DB. Defaults to logging
// the error.
func WithErrorHandler(h func(error)) Option {
	return func(o *options) { o.errorHandler = h }
}

// WithChunkSize sets the most samples, summed over an iterator's channels, that one
// chunk of a fixed-span Next or Prev holds. A run of equal timestamps can exceed it.
// Defaults to 8,388,608 samples. IteratorConfig.AutoChunkSize sets the chunk size of
// an automatic span, per channel.
func WithChunkSize(size int64) Option {
	return func(o *options) { o.chunkSize = size }
}
