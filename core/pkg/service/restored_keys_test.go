// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel keys after the data of a backup is put back", func() {
	const current, next = "0.63.0", "0.64.0"
	var root string
	BeforeEach(func() {
		root = MustSucceed(os.MkdirTemp("", "synnax-keys"))
		DeferCleanup(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
	})

	// inCore calls f on a start of a Core of version on dir.
	inCore := func(
		ctx SpecContext,
		dir, version string,
		f func(n testutil.Node, l *service.Layer),
	) {
		GinkgoHelper()
		life := context.WithoutCancel(ctx)
		clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
			ErrorHandler: func(err error) { panic(err) },
		}))
		st := MustSucceed(storage.OpenLayer(life, storage.LayerConfig{
			Dirname:     dir,
			Version:     version,
			LogFileSize: storagetestutil.LogFileSize,
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		}))
		stopStorage := StartRun(st.Run)
		n := testutil.OpenNode(life, distribution.LayerConfig{Storage: st})
		clocks.Bind(n.Channel)
		l := MustSucceed(layer.Open(ctx, n))
		if st.Update != nil {
			Expect(st.Update.Commit()).To(Succeed())
		}
		f(n, l)
		Expect(l.Close(ctx)).To(Succeed())
		Expect(n.Close()).To(Succeed())
		stopStorage()
		Expect(st.Close(life)).To(Succeed())
	}
	create := func(
		ctx context.Context,
		n testutil.Node,
		l *service.Layer,
		ch channel.Channel,
	) channel.Key {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	remove := func(
		ctx context.Context, n testutil.Node, l *service.Layer, key channel.Key,
	) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Delete(ctx, key, false)
		})).To(Succeed())
	}
	stored := func(name string) channel.Channel {
		return channel.Channel{Name: name, DataType: telem.Float32T}
	}
	free := func(name string) channel.Channel {
		return channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
	}

	DescribeTable("Should give no key a second time after a restore", func(
		ctx SpecContext,
		config func(name string) channel.Channel,
	) {
		lost, restored := filepath.Join(root, "lost"), filepath.Join(root, "restored")
		var (
			backup bytes.Buffer
			last   channel.Key
		)
		inCore(ctx, lost, current, func(n testutil.Node, l *service.Layer) {
			create(ctx, n, l, config("before"))
			Expect(n.Storage.WriteBackup(ctx, &backup)).To(Succeed())
			last = create(ctx, n, l, config("after"))
		})
		Expect(storage.Rebuild(ctx, storage.RebuildConfig{
			Backup:       bytes.NewReader(backup.Bytes()),
			Confirm:      func() bool { return true },
			CheckStore:   func(context.Context, kv.DB) error { return nil },
			WriteKeyFile: func() error { return nil },
			KeyFilename:  "secrets.key",
		}, storage.LayerConfig{Dirname: restored, Version: current})).To(BeTrue())
		inCore(ctx, restored, current, func(n testutil.Node, l *service.Layer) {
			Expect(create(ctx, n, l, config("new"))).To(BeNumerically(">", last))
		})
	},
		Entry("for a stored channel", stored),
		Entry("for a free channel", free),
		SpecTimeout(time.Minute),
	)

	DescribeTable("Should give no key a second time after the undo of an update", func(
		ctx SpecContext,
		config func(name string) channel.Channel,
		deleted bool,
	) {
		dir := filepath.Join(root, "data")
		inCore(ctx, dir, current, func(n testutil.Node, l *service.Layer) {
			create(ctx, n, l, config("before"))
		})
		var last channel.Key
		inCore(ctx, dir, next, func(n testutil.Node, l *service.Layer) {
			last = create(ctx, n, l, config("after"))
			if deleted {
				remove(ctx, n, l, last)
			}
		})
		backups := MustSucceed(storage.NewBackups(storage.BackupsConfig{Dirname: dir}))
		Expect(MustSucceed(backups.Undo()).Backup.Version).To(Equal(current))
		inCore(ctx, dir, current, func(n testutil.Node, l *service.Layer) {
			Expect(create(ctx, n, l, config("new"))).To(BeNumerically(">", last))
		})
	},
		Entry("for a stored channel", stored, false),
		Entry("for a stored channel that was deleted", stored, true),
		Entry("for a free channel", free, false),
		SpecTimeout(time.Minute),
	)
})
