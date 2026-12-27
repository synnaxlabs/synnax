// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestChannel(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Distribution Channel Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	errDiskFull = errors.New("disk full")
	// stored and free are new channels with a key of a Core and a free key.
	stored = channel.Channel{Name: "stored", DataType: telem.TimestampT}
	free   = channel.Channel{
		RawKey:   channel.FreeKey,
		Name:     "free",
		DataType: telem.Float32T,
		Virtual:  true,
	}
)

// faultKV counts the Sets that reach the store, holds each Set while a hold is on, and
// fails each Set while failing is true.
type faultKV struct {
	kv.ReadWriter
	sets    *atomic.Int64
	failing *atomic.Bool
	gate    *atomic.Pointer[chan struct{}]
	// held receives when a Set starts to wait for a hold.
	held chan struct{}
}

func newFaultKV(db kv.ReadWriter) faultKV {
	return faultKV{
		ReadWriter: db,
		sets:       &atomic.Int64{},
		failing:    &atomic.Bool{},
		gate:       &atomic.Pointer[chan struct{}]{},
		held:       make(chan struct{}, 1),
	}
}

func (k faultKV) Set(ctx context.Context, key, value []byte) error {
	if gate := k.gate.Load(); gate != nil {
		select {
		case k.held <- struct{}{}:
		default:
		}
		select {
		case <-*gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if k.failing.Load() {
		return errDiskFull
	}
	k.sets.Add(1)
	return k.ReadWriter.Set(ctx, key, value)
}

// hold holds each later Set until release.
func (k faultKV) hold() (release func()) {
	gate := make(chan struct{})
	k.gate.Store(&gate)
	return sync.OnceFunc(func() {
		k.pass()
		close(gate)
	})
}

// pass lets each later Set through. A Set that waits already still waits for release.
func (k faultKV) pass() { k.gate.Store(nil) }

// openService opens the service of the Core with the key host on db.
func openService(
	ctx context.Context,
	db kv.ReadWriter,
	host node.Key,
) *channel.Service {
	GinkgoHelper()
	return MustSucceed(channel.NewService(ctx, channel.ServiceConfig{
		HostKey: host,
		KV:      db,
	}))
}

// allocate returns the key that svc gives a new channel.
func allocate(
	ctx context.Context,
	svc *channel.Service,
	ch channel.Channel,
) channel.Key {
	GinkgoHelper()
	return MustSucceed(svc.Allocate(ctx, []channel.Channel{ch}))[0].Key()
}
