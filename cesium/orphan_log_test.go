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
	jsonv2 "encoding/json/v2"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Orphan pass", func() {
	It("Should end before a Delete removes the directory of a torn key", func(
		ctx SpecContext,
	) {
		open := func(fs xfs.FS) *cesium.DB {
			GinkgoHelper()
			return MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
			))
		}
		disk := xfs.NewMem()
		db := open(disk)
		stop := GoRun(ctx, db.Run)
		Expect(stop()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		// The directory of a virtual channel of the old layout leaves key 1, with no
		// segment, torn.
		Expect(meta.Write(
			MustSucceed(disk.Sub("1")),
			cesium.Channel{Key: 1, Virtual: true, DataType: telem.StringT},
			json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true)),
		)).To(Succeed())
		gate := rootListGateFS{
			FS:      disk,
			armed:   &atomic.Bool{},
			held:    make(chan struct{}),
			once:    &sync.Once{},
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(gate.release) })
		DeferCleanup(release)
		db = open(gate)
		Expect(db.Keys()).To(ContainElement(HaveField("Key", cesium.ChannelKey(1))))
		gate.armed.Store(true)
		stop = GoRun(ctx, db.Run)
		Eventually(gate.held).WithTimeout(10 * time.Second).Should(BeClosed())
		deleted := make(chan error, 1)
		go func() { deleted <- db.Delete([]cesium.ChannelKey{1}) }()
		Consistently(deleted).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())
		Expect(disk.Exists("1")).To(BeTrue())
		release()
		Eventually(deleted).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
		Eventually(disk.Exists).WithArguments("1").Should(BeFalse())
		Expect(stop()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
	})
})

// rootListGateFS holds each List of its root while armed, until release closes. It
// closes held at the first hold.
type rootListGateFS struct {
	xfs.FS
	armed   *atomic.Bool
	held    chan struct{}
	once    *sync.Once
	release chan struct{}
}

func (f rootListGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	f.FS = sub
	return f, nil
}

func (f rootListGateFS) List(name string) ([]xfs.FileInfo, error) {
	if name == "" && f.armed.Load() {
		f.once.Do(func() { close(f.held) })
		<-f.release
	}
	return f.FS.List(name)
}
