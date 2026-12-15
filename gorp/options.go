// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/override"
)

type Option func(o *options)

// WithCodec sets the encoder (and decoder) used to serialize entries. Reading data
// encoded in a different format may cause undefined behavior.
func WithCodec(codec encoding.Codec) Option {
	return func(opts *options) { opts.Codec = codec }
}

// WithMaxDeleteSize sets the most entries that one Delete or Retarget may delete or
// rewrite once references cascade, detach, and retarget. A larger change fails before
// it changes anything. The default is 1 << 20.
func WithMaxDeleteSize(n int) Option {
	return func(opts *options) { opts.MaxDeleteSize = n }
}

// WithWaitWarning sets the wait past which OpenTx and WithSnapshot warn about the lock,
// a commit warns about its delivery, and OpenTable warns about DB.Run. d must not be
// negative. Zero keeps the default of 500 ms.
func WithWaitWarning(d time.Duration) Option {
	return func(opts *options) { opts.WaitWarning = d }
}

// WithInstrumentation sets the instrumentation that the DB logs to.
func WithInstrumentation(ins alamos.Instrumentation) Option {
	return func(opts *options) { opts.Instrumentation = ins }
}

// options holds the configuration applied to a DB and inherited by
// every Tx opened from it.
type options struct {
	// Codec encodes and decodes entries to and from the underlying KV.
	encoding.Codec
	// MaxDeleteSize is the most entries that one Delete or Retarget may change.
	MaxDeleteSize int
	// WaitWarning is the wait past which the DB warns.
	WaitWarning time.Duration
	// Instrumentation is where the DB logs.
	Instrumentation alamos.Instrumentation
}

func defaultOptions() options {
	return options{
		Codec:         encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec),
		MaxDeleteSize: 1 << 20,
		WaitWarning:   500 * time.Millisecond,
	}
}

func newOptions(opts []Option) options {
	o := defaultOptions()
	for _, opt := range opts {
		opt(&o)
	}
	return overrideOptions(o)
}

func overrideOptions(o options) options {
	def := defaultOptions()
	o.Codec = override.Nil(def.Codec, o.Codec)
	o.MaxDeleteSize = override.Numeric(def.MaxDeleteSize, o.MaxDeleteSize)
	o.WaitWarning = override.Numeric(def.WaitWarning, o.WaitWarning)
	return o
}
