// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"path"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errInjected = errors.New("injected fault")

// failOnce fails the first file operation that match accepts after it is armed.
type failOnce struct {
	match func(op, name string) bool
	armed atomic.Bool
}

func (f *failOnce) err(op, name string) error {
	if f.match(op, name) && f.armed.CompareAndSwap(true, false) {
		return errInjected
	}
	return nil
}

// failOnceFS calls each of its fails before each Open and Remove, in each directory.
type failOnceFS struct {
	xfs.FS
	fails []*failOnce
	dir   string
}

func (f failOnceFS) fail(op, name string) error {
	for _, fail := range f.fails {
		if err := fail.err(op, path.Join(f.dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (f failOnceFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return failOnceFS{FS: sub, fails: f.fails, dir: path.Join(f.dir, name)}, nil
}

func (f failOnceFS) Open(name string, flag int) (xfs.File, error) {
	if err := f.fail("open", name); err != nil {
		return nil, err
	}
	return f.FS.Open(name, flag)
}

func (f failOnceFS) Remove(name string) error {
	if err := f.fail("remove", name); err != nil {
		return err
	}
	return f.FS.Remove(name)
}

var _ = Describe("Create after a failed create", func() {
	It("Should keep the record of a channel created again after a failed create left "+
		"its meta file", func(ctx SpecContext) {
		const index, data cesium.ChannelKey = 1, 7
		openData := &failOnce{match: func(op, name string) bool {
			return op == "open" && strings.HasPrefix(name, "7/") &&
				!strings.HasPrefix(name, "7/meta.json")
		}}
		removeDir := &failOnce{match: func(op, name string) bool {
			return op == "remove" && name == "7"
		}}
		mem := xfs.NewMem()
		db := openDBOnFS(
			ctx,
			failOnceFS{FS: mem, fails: []*failOnce{openData, removeDir}},
		)
		stop := GoRun(ctx, db.Run)
		closeDB := sync.OnceValue(func() error {
			return errors.Join(stop(), db.Close(ctx))
		})
		DeferCleanup(func() { Expect(closeDB()).To(Succeed()) })
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      index,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		openData.armed.Store(true)
		removeDir.armed.Store(true)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      data,
			Index:    index,
			DataType: telem.Float32T,
		})).To(MatchError(errInjected))
		Expect(mem.Exists(path.Join("7", "meta.json"))).To(BeTrue())
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      data,
			Index:    index,
			DataType: telem.Int64T,
		})).To(Succeed())
		Expect(db.RetrieveChannel(ctx, data)).To(HaveField("DataType", telem.Int64T))
		Expect(closeDB()).To(Succeed())
		db = mustOpenDBOnFS(ctx, mem)
		Expect(db.RetrieveChannel(ctx, data)).To(HaveField("DataType", telem.Int64T))
	})
})
