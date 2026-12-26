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
	"io"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// faultyKV fails one read, counted down by left, with ErrFault.
type faultyKV struct {
	kv.DB
	left atomic.Int64
}

func (f *faultyKV) fault() error {
	if f.left.Add(-1) == 0 {
		return ErrFault
	}
	return nil
}

func (f *faultyKV) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if err := f.fault(); err != nil {
		return nil, nil, err
	}
	return f.DB.Get(key, opts...)
}

func (f *faultyKV) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if err := f.fault(); err != nil {
		return nil, err
	}
	return f.DB.OpenIterator(opts)
}

func (f *faultyKV) OpenTx() kv.Tx { return faultyTx{Tx: f.DB.OpenTx(), kv: f} }

type faultyTx struct {
	kv.Tx
	kv *faultyKV
}

func (t faultyTx) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if err := t.kv.fault(); err != nil {
		return nil, nil, err
	}
	return t.Tx.Get(key, opts...)
}

func (t faultyTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if err := t.kv.fault(); err != nil {
		return nil, err
	}
	return t.Tx.OpenIterator(opts)
}

var _ = Describe("OpenService on a DB that fails", func() {
	It("Should fail with the fault of a read, and open once no read fails", func(
		ctx SpecContext,
	) {
		faults := &faultyKV{DB: memkv.New()}
		db := DeferClose(gorp.Wrap(faults))
		StartRun(db.Run)
		cfg, _ := serviceConfig(ctx, testutil.NewNode(ctx), db)
		failed := 0
		for read := int64(1); ; read++ {
			faults.left.Store(read)
			svc, err := channel.OpenService(ctx, cfg)
			hit := faults.left.Swap(0) <= 0
			if err != nil {
				Expect(err).To(MatchError(ErrFault))
				failed++
				continue
			}
			Expect(svc.Close()).To(Succeed())
			if !hit {
				break
			}
		}
		Expect(failed).To(BeNumerically(">", 0))
	})
})
