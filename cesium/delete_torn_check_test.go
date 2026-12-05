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
	"strconv"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// failRemoveOnceFS fails the first Remove of name with err. Each later Remove of name
// goes through.
type failRemoveOnceFS struct {
	xfs.FS
	name   string
	err    error
	failed *atomic.Bool
}

func (f failRemoveOnceFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f failRemoveOnceFS) Remove(name string) error {
	if name == f.name && f.failed.CompareAndSwap(false, true) {
		return f.err
	}
	return f.FS.Remove(name)
}

var _ = Describe("Check: a removal that fails after its Drop", func() {
	It("Should leave the key torn and not deleting, so that Keys lists it once, "+
		"refuse a create of the key until the next Open removes its directory, and "+
		"keep the channel that a later create makes", func(ctx SpecContext) {
		var (
			mem    = xfs.NewMem()
			key    = GenerateChannelKey()
			dir    = strconv.Itoa(int(key))
			errDir = errors.New("the removal of the directory failed")
			failed = make(chan error, 8)
			db     *cesium.DB
			ch     = cesium.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
		)
		reopen := func() {
			GinkgoHelper()
			Expect(db.Close()).To(Succeed())
			db = MustSucceed(
				cesium.Open(ctx, "", cesium.WithFS(mem), cesium.WithPointerLog()),
			)
		}
		DeferCleanup(func() {
			if db != nil {
				Expect(db.Close()).To(Succeed())
			}
		})
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(failRemoveOnceFS{
				FS:     mem,
				name:   dir,
				err:    errDir,
				failed: new(atomic.Bool),
			}),
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(func(err error) { failed <- err }),
		))
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(ctx, ch)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(failed).Should(Receive(MatchError(errDir)))
		ofKey := func() []cesium.StoredKey {
			GinkgoHelper()
			var stored []cesium.StoredKey
			for _, k := range MustSucceed(db.Keys()) {
				if k.Key == key {
					stored = append(stored, k)
				}
			}
			return stored
		}
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: key}}))
		Expect(db.CreateChannel(ctx, ch)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its delete has not finished")),
		))
		stop()
		reopen()
		Expect(mem.Exists(dir)).To(BeFalse())
		Expect(ofKey()).To(BeEmpty())
		Expect(db.CreateChannel(ctx, ch)).To(Succeed())
		created := MustSucceed(db.RetrieveChannel(ctx, key))
		Expect(created.IsIndex).To(BeTrue())
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: key}}))
		reopen()
		Expect(db.RetrieveChannel(ctx, key)).To(Equal(created))
	})
})
