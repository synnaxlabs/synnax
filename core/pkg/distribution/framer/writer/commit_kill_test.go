// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	killDirEnv    = "SYNNAX_COMMIT_KILL_DIR"
	killModeEnv   = "SYNNAX_COMMIT_KILL_MODE"
	killPeriod    = 10 * time.Millisecond
	killPerCommit = 25
)

// killMode is how the killed process makes its writes durable.
type killMode struct {
	name string
	// manual turns auto commit off, and commits makes the process call Commit after
	// each killPerCommit writes and report only what a Commit covered.
	manual, commits bool
	interval        telem.TimeSpan
	// durable is true when the contract says that a kill loses no reported sample.
	durable bool
}

var killModes = []killMode{
	{name: "auto commit, interval 1 s (default)", interval: telem.Second},
	{
		name:     "auto commit, sync each write",
		interval: writer.AlwaysIndexPersistOnAutoCommit,
		durable:  true,
	},
	{
		name:     "auto commit 1 s, explicit Commit",
		interval: telem.Second,
		commits:  true,
		durable:  true,
	},
	{
		name:     "no auto commit, explicit Commit",
		interval: telem.Second,
		commits:  true,
		manual:   true,
		durable:  true,
	},
}

func openKillLayer(
	ctx context.Context,
	dir string,
) (*storage.Layer, func() error) {
	GinkgoHelper()
	layer := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:   dir,
		Version:   "0.0.0",
		ClockKeys: newClockKeys,
	}))
	return layer, GoRun(ctx, layer.Run)
}

// TestCommitKillProcess is the process that the kill specs start and kill. It writes a
// sample each killPeriod to a data directory on disk, and prints the index and the
// stamp of a sample once a write or a Commit that covers it returned.
func TestCommitKillProcess(t *testing.T) {
	dir := os.Getenv(killDirEnv)
	if dir == "" {
		t.Skip("runs only as a child of the kill specs")
	}
	RegisterTestingT(t)
	mode := killModes[MustSucceed(strconv.Atoi(os.Getenv(killModeEnv)))]
	layer, _ := openKillLayer(t.Context(), dir)
	layer.TS.SetRecordedClocks(nil)
	node := testutil.OpenNode(t.Context(), distribution.LayerConfig{Storage: layer})
	keys := testutil.ChannelKeys(MustSucceed(node.CreateChannels(
		t.Context(),
		[]channel.Channel{{Name: "data", DataType: telem.Int64T}},
	)))
	w := MustSucceed(node.Framer.OpenWriter(t.Context(), writer.Config{
		ControlSubject:           testSubject,
		Keys:                     keys,
		EnableAutoCommit:         new(!mode.manual),
		AutoIndexPersistInterval: mode.interval,
		Sync:                     new(true),
	}))
	MustSucceed(fmt.Fprintf(os.Stdout, "key %d 0\n", keys[0]))
	tick := time.NewTicker(killPeriod)
	defer tick.Stop()
	for i := int64(0); ; i++ {
		<-tick.C
		stamp := telem.Now()
		if !MustSucceed(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[keys[0]], keys[0]},
			[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV(i)},
		))) {
			t.Fatal("the write was refused")
		}
		if mode.commits {
			if (i+1)%killPerCommit != 0 {
				continue
			}
			if _, ok, err := w.Commit(); err != nil || !ok {
				t.Fatalf("the commit failed: authorized=%v, err=%v", ok, err)
			}
		}
		MustSucceed(fmt.Fprintf(os.Stdout, "ack %d %d\n", i, stamp))
	}
}

// killAfter starts the process, kills it once it reported sample at, and returns the
// key of its channel and the last sample that it reported.
func killAfter(
	dir string,
	mode int,
	at int64,
) (key cesium.ChannelKey, last int64, stamp telem.TimeStamp) {
	GinkgoHelper()
	cmd := exec.Command(
		MustSucceed(os.Executable()),
		"-test.run=^TestCommitKillProcess$",
	)
	cmd.Env = append(
		os.Environ(),
		killDirEnv+"="+dir,
		killModeEnv+"="+strconv.Itoa(mode),
	)
	cmd.Stderr = GinkgoWriter
	out := bufio.NewScanner(MustSucceed(cmd.StdoutPipe()))
	Expect(cmd.Start()).To(Succeed())
	killed := false
	// Kill sends SIGKILL, so the process runs no more code.
	kill := func() {
		GinkgoHelper()
		if !killed {
			killed = true
			Expect(cmd.Process.Kill()).To(Succeed())
		}
	}
	// A failed spec must not leave the process running.
	defer kill()
	last = -1
	for out.Scan() {
		var (
			kind string
			n, s int64
		)
		if _, err := fmt.Sscanf(out.Text(), "%s %d %d", &kind, &n, &s); err != nil {
			continue
		}
		switch kind {
		case "key":
			key = cesium.ChannelKey(n)
		case "ack":
			last, stamp = n, telem.TimeStamp(s)
			if n >= at {
				kill()
			}
		}
	}
	Expect(killed).To(BeTrue(), "the process ended before the kill")
	var exit *exec.ExitError
	Expect(errors.As(cmd.Wait(), &exit)).To(BeTrue())
	return key, last, stamp
}

var _ = Describe("A Core killed after a commit", func() {
	DescribeTable("Should keep the samples that the contract calls durable",
		func(ctx SpecContext, m int) {
			dir := filepath.Join(GinkgoT().TempDir(), "data")
			key, last, stamp := killAfter(dir, m, 200)
			layer, stop := openKillLayer(ctx, dir)
			values := storedValues(ctx, layer.TS, telem.TimeRangeMax, key)
			Expect(stop()).To(Succeed())
			Expect(layer.Close(ctx)).To(Succeed())
			for i, v := range values {
				Expect(v).To(Equal(int64(i)), "the stored samples are no prefix")
			}
			Expect(stamp).ToNot(BeZero())
			if killModes[m].durable {
				Expect(len(values)).To(BeNumerically(">", last))
			}
		},
		func(m int) string { return killModes[m].name },
		Entry(nil, SpecTimeout(time.Minute), 0),
		Entry(nil, SpecTimeout(time.Minute), 1),
		Entry(nil, SpecTimeout(time.Minute), 2),
		Entry(nil, SpecTimeout(time.Minute), 3),
	)
})
