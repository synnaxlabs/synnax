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
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
)

// holdKV fails the commit of each transaction while fail is set. It holds the first
// commit that it fails until release.
type holdKV struct {
	kv.DB
	held    chan struct{}
	free    chan struct{}
	release func()
	fail    atomic.Bool
	first   atomic.Bool
}

func newHoldKV(db kv.DB) *holdKV {
	h := &holdKV{DB: db, held: make(chan struct{}), free: make(chan struct{})}
	h.release = sync.OnceFunc(func() { close(h.free) })
	return h
}

func (h *holdKV) OpenTx() kv.Tx { return holdTx{Tx: h.DB.OpenTx(), kv: h} }

type holdTx struct {
	kv.Tx
	kv *holdKV
}

func (t holdTx) Commit(ctx context.Context, opts ...any) error {
	if !t.kv.fail.Load() {
		return t.Tx.Commit(ctx, opts...)
	}
	if t.kv.first.CompareAndSwap(false, true) {
		close(t.kv.held)
		<-t.kv.free
	}
	return errors.New("commit failed")
}

var _ = Describe("Check: a status that arrives during a failed pass", func() {
	It("Should raise the newer status of the key, not the status of the pass", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		reporter := fault.New(fault.Config{})
		DeferCleanup(StartRun(reporter.Run))
		flaky := newHoldKV(node.Storage.KV)
		DeferCleanup(flaky.release)
		flaky.fail.Store(true)
		reporter.Handle(errors.New("older fault"))
		reporter.Bind(gorp.Wrap(
			flaky,
			gorp.WithCodec(encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec)),
		), layer.Status)
		Eventually(flaky.held).Should(BeClosed())
		reporter.Handle(errors.New("newer fault"))
		flaky.fail.Store(false)
		flaky.release()
		Eventually(func() (status.Status[any], error) {
			var st status.Status[any]
			err := layer.Status.NewRetrieve[any]().
				Where(status.MatchKeys[any]("storage_fault/other")).
				Entry(&st).
				Exec(ctx, node.DB)
			return st, err
		}).WithTimeout(5 * time.Second).
			Should(HaveField("Description", Equal("newer fault")))
	})
})
