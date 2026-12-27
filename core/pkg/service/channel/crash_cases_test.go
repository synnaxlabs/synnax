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
	"fmt"
	"sync/atomic"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

// deleteCases counts the crash images that a recovery finds in each state of a delete
// of a channel. The Core removes the record and saves a pending drop in one commit.
// Cesium logs a delete intent, the Core clears the pending drop, and Cesium removes the
// directory in the background and then ends the intent.
type deleteCases struct {
	// recorded is a pending drop whose record survived. The Core saves the pending drop
	// with the delete of the record, so no image holds one.
	recorded int
	// committed is a pending drop whose channel Cesium still holds.
	committed int
	// cutRemoval is a pending drop whose channel Cesium dropped, and whose directory a
	// crash kept.
	cutRemoval int
	// cutClear is a pending drop whose channel and directory are gone. Only a removal
	// that ends before the clear of the pending drop reaches it, so no spec needs one.
	cutClear int
	// swept is a delete intent of Cesium whose pending drop the Core cleared: the
	// removal of the directory is left to the recovery of Cesium.
	swept int
}

// observe counts the state of each delete of image. It reads an exact copy of image,
// so the recovery under test opens the files as the crash left them.
func (c *deleteCases) observe(ctx context.Context, image *fault.FS) {
	GinkgoHelper()
	if !MustSucceed(image.Exists("kv")) || !MustSucceed(image.Exists("cesium")) {
		return
	}
	cp := MustSucceed(image.Crash(fault.CrashConfig{}))
	e := &crashEngine{fs: cp, removing: &atomic.Int32{}}
	defer func() { Expect(e.Close(ctx)).To(Succeed()) }()
	Expect(e.openKV(ctx, MustSucceed(cp.Sub("kv")))).To(Succeed())
	var pending []channel.PendingDrop
	Expect(gorp.BindValues(
		gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](),
		&pending,
	).Exec(ctx, e.db)).To(Succeed())
	// The recovery under test reports an image that Cesium cannot open.
	ts, err := openCrashCesium(
		ctx,
		MustSucceed(cp.Sub("cesium")),
		cesium.WithIdentity(MustSucceed(e.identity())),
	)
	if err != nil {
		return
	}
	e.closers = append(e.closers, func() error { return ts.Close(ctx) })
	// Open loads the intents, and Run ends them, so the keys come before Run.
	live, deleting := set.New[cesium.ChannelKey](), set.New[cesium.ChannelKey]()
	for _, k := range MustSucceed(ts.Keys()) {
		if k.Deleted {
			deleting.Add(k.Key)
		} else {
			live.Add(k.Key)
		}
	}
	e.closers = append(e.closers, goRun(ctx, ts.Run))
	c.tally(ctx, image, e, pending, live, deleting)
}

// tally counts each key of pending and of deleting, the keys whose delete intent
// Cesium holds.
func (c *deleteCases) tally(
	ctx context.Context,
	image *fault.FS,
	e *crashEngine,
	pending []channel.PendingDrop,
	live, deleting set.Set[cesium.ChannelKey],
) {
	GinkgoHelper()
	recorded := func(key channel.Key) bool {
		GinkgoHelper()
		ch := new(channel.Channel)
		err := gorp.NewRetrieve[channel.Key, *channel.Channel]().
			Where(gorp.MatchKeys[channel.Key, *channel.Channel](key)).
			Entry(&ch).
			Exec(ctx, e.db)
		if err == nil {
			return true
		}
		Expect(err).To(MatchError(query.ErrNotFound))
		return false
	}
	for _, d := range pending {
		for _, key := range d.Keys {
			k := cesium.ChannelKey(key)
			deleting.Remove(k)
			switch {
			case recorded(key):
				c.recorded++
			case live.Contains(k):
				c.committed++
			case MustSucceed(image.Exists(fmt.Sprintf("cesium/%d", k))):
				c.cutRemoval++
			default:
				c.cutClear++
			}
		}
	}
	for k := range deleting {
		if !recorded(channel.Key(k)) {
			c.swept++
		}
	}
}

// run runs the crash table in one mode under profile, and counts the cases it reaches.
func (c *deleteCases) run(
	ctx context.Context,
	profile crash.Profile,
	dirsDurable bool,
) {
	GinkgoHelper()
	_, err := crash.Run(ctx, crash.Config{
		Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
			if image, ok := fs.(*fault.FS); ok {
				c.observe(ctx, image)
			}
			return openEngine(ctx, fs, dirsDurable)
		},
		Commits:    4,
		Stride:     1,
		Profile:    profile,
		Exhaustive: true,
	})
	var v *crash.Violation
	Expect(err == nil || errors.As(err, &v)).To(BeTrue(), "run failed: %v", err)
}

var _ = Describe("Crash adapter, delete cases", func() {
	It("Should reach each crash case of a delete in the crash table",
		func(ctx SpecContext) {
			var cases deleteCases
			for _, profile := range []crash.Profile{crash.Strict, crash.Partial} {
				cases.run(ctx, profile, false)
				cases.run(ctx, profile, true)
			}
			Expect(cases.recorded).To(BeZero())
			Expect(cases.committed).To(BeNumerically(">", 0))
			Expect(cases.cutRemoval).To(BeNumerically(">", 0))
			Expect(cases.swept).To(BeNumerically(">", 0))
		},
	)
})
