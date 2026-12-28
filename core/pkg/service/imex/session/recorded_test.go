// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Recorded data", func() {
	It("Should fail the plan of a delete when storage cannot tell of its data", func(
		ctx SpecContext,
	) {
		faulty := fstestutil.WrapFaultyFS(xfs.NewMem())
		now := timetestutil.NewClock(time.Now())
		// The clocks have keys that name no channel.
		var clocks atomic.Uint32
		clocks.Store(1 << 19)
		store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        vfs.NewMem(),
			TSFS:        faulty,
			LogFileSize: storagetestutil.LogFileSize,
			PartSize:    telem.Byte,
			Clock:       now,
			ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
				last := clocks.Add(uint32(n))
				return lo.RangeFrom(last-uint32(n), n), nil
			},
		}))
		StartRun(store.Run)
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		c := core{Layer: MustOpenContext(layer.Open(ctx, node)), db: node.DB}
		p := c.createProject(ctx, "Stand 3")
		feed := c.createGroup(ctx, group.Group{
			Name:   "feed",
			Scope:  resource.TypeChannel,
			Parent: new(p.ResourceID()),
		})
		ch := c.createChannel(ctx, "spare", telem.Float32T, feed, &p.Key, nil)
		w := MustSucceed(c.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{ch.Key()},
			Start:          telem.Now(),
			ArrivalTimed:   new(true),
			ControlSubject: control.Subject{Name: "stand"},
		}))
		inPart := func(name string) bool { return strings.HasSuffix(name, ".part") }
		// Storage keeps where the newest samples are in memory. A switch of its log,
		// at most once a day, moves that to a part on the disk.
		Eventually(func() []xfs.FileInfo {
			Expect(w.Write(frame.NewUnary(
				ch.Key(), telem.NewSeriesV[float32](1, 2),
			))).To(BeTrue())
			MustSucceed2(w.Commit())
			now.Advance(25 * time.Hour)
			return MustSucceed(faulty.List("data/cesium"))
		}).WithTimeout(10 * time.Second).
			Should(ContainElement(HaveField("Name()", Satisfy(inPart))))
		Expect(w.Close()).To(Succeed())

		tree := session.NewTree(
			ctx, c.ImEx, c.Channel, c.Resource, c.db, nil, p.ResourceID(),
		)
		files := contents(append(
			MustSucceed(tree.Files(resource.TypeChannel)), MustSucceed(tree.Header()),
		))
		unit := session.Unit{
			Path: standFolder, Project: &p.Key, Files: files, Commit: firstCommit,
		}
		first := MustSucceed(c.Applier.Read(ctx, unit))
		c.write(ctx, func(tx gorp.Tx) error {
			_, err := c.Applier.Apply(ctx, tx, first, session.UnitOptions{})
			return err
		})
		unit.Base, unit.BaseFiles = new(firstCommit), files
		unit.Files = map[string]string{
			standFolder + "/project.json": files[standFolder+"/project.json"],
		}
		read := MustSucceed(c.Applier.Read(ctx, unit))
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		faulty.SetOptions(fstestutil.WithFailWhere(fstestutil.FaultOpReadAt, inPart))
		defer faulty.SetOptions()
		Expect(c.Applier.Plan(ctx, tx, read, session.UnitOptions{})).
			Error().To(MatchError(fstestutil.ErrFault))
	})
})
