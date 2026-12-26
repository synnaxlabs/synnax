// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair", func() {
	var (
		dir   string
		asked bool
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		asked = false
	})
	yes := func(cesium.Report) bool { return true }
	decline := func(cesium.Report) bool {
		asked = true
		return false
	}

	It("Should report nothing and call no confirm for data that opens", func(
		ctx SpecContext,
	) {
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2})
		rep := MustSucceed(storage.Repair(ctx, decline, PointerLog(dir)))
		Expect(asked).To(BeFalse(), "Repair called confirm")
		Expect(rep.BadFrames).To(BeEmpty())
		Expect(rep.Repaired).To(BeFalse())
		Expect(Stamps(ctx, dir)).To(HaveLen(2))
	})

	It("Should rebuild the commit of a bad frame, so the layer opens", func(
		ctx SpecContext,
	) {
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3, 4},
			[]telem.TimeStamp{5})
		BreakCommit(dir, 3*telem.SecondTS)
		Expect(storage.OpenLayer(ctx, PointerLog(dir), storage.LayerConfig{
			UpdateDisabled: new(true),
		})).Error().
			To(MatchError(ContainSubstring("corrupt")))
		rep := MustSucceed(storage.Repair(ctx, yes, PointerLog(dir)))
		Expect(rep.BadFrames).To(HaveLen(1))
		Expect(rep.Rebuilt).To(HaveLen(1))
		Expect(rep.Repaired).To(BeTrue())
		Expect(Stamps(ctx, dir)).To(Equal([]telem.TimeStamp{
			1 * telem.SecondTS,
			2 * telem.SecondTS,
			3 * telem.SecondTS,
			4 * telem.SecondTS,
			5 * telem.SecondTS,
		}))
	})

	It("Should store the identity of the new database of a root whose heads and logs "+
		"are lost, so the layer opens it", func(ctx SpecContext) {
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2})
		ts := filepath.Join(dir, "cesium")
		for _, pattern := range []string{"*.head", "*.log"} {
			for _, name := range MustSucceed(filepath.Glob(filepath.Join(ts, pattern))) {
				Expect(os.Remove(name)).To(Succeed())
			}
		}
		segs := MustSucceed(filepath.Glob(filepath.Join(ts, "*", "*.seg")))
		Expect(segs).ToNot(BeEmpty())
		Expect(storage.OpenLayer(ctx, PointerLog(dir))).Error().
			To(MatchError(ContainSubstring("are lost")))
		rep := MustSucceed(storage.Repair(ctx, yes, PointerLog(dir)))
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.Unrecovered).To(HaveLen(len(segs)))
		for _, name := range segs {
			Expect(name + ".unrecovered").To(BeAnExistingFile())
		}
		l := MustSucceed(storage.OpenLayer(ctx, PointerLog(dir)))
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should refuse while an update of the data did not commit, and change nothing",
		func(ctx SpecContext) {
			WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3})
			BreakCommit(dir, 3*telem.SecondTS)
			logFile := filepath.Clean(
				filepath.Join(dir, "cesium", "0000000000000001.log"),
			)
			before := MustSucceed(os.ReadFile(logFile))
			Expect(os.WriteFile(
				filepath.Join(dir, "UPDATING"),
				[]byte("backup\n0.60.0"),
				0o600,
			)).To(Succeed())
			Expect(storage.Repair(ctx, decline, PointerLog(dir))).Error().To(And(
				MatchError(func(err error) bool {
					return errors.Is(err, storage.ErrRefused)
				}, "storage.ErrRefused"),
				MatchError(ContainSubstring("update of the data to Core 0.60.0")),
				MatchError(ContainSubstring("`synnax repair`")),
			))
			Expect(asked).To(BeFalse(), "Repair called confirm")
			Expect(os.ReadFile(logFile)).To(Equal(before))
		})

	It("Should repair the data that a failed update to this Core put back, so the "+
		"older Core opens it and the update runs again", func(ctx SpecContext) {
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3, 4},
			[]telem.TimeStamp{5})
		Expect(os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.63.0"), 0o600)).
			To(Succeed())
		older := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		newer := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.64.0",
			LogFileSize: LogFileSize,
		}
		Expect(storage.Repair(ctx, decline, newer)).Error().To(And(
			MatchError(func(err error) bool {
				return errors.Is(err, storage.ErrRefused)
			}, "storage.ErrRefused"),
			MatchError(ContainSubstring("Start Core 0.64.0 on the data")),
		))
		Expect(asked).To(BeFalse(), "Repair called confirm")
		l := MustSucceed(storage.OpenLayer(ctx, newer))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(l.Update.Undo(ctx, errors.New("crashed"))).
			To(MatchError(HavePrefix("Update to Core 0.64.0 failed: crashed.")))
		Expect(storage.OpenLayer(ctx, newer)).Error().
			To(MatchError(ContainSubstring("Update to Core 0.64.0 failed")))
		BreakCommit(dir, 3*telem.SecondTS)
		rep := MustSucceed(storage.Repair(ctx, yes, newer))
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.Rebuilt).To(HaveLen(1))
		l = MustSucceed(storage.OpenLayer(ctx, older))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(newBackups(dir).Retry()).To(Equal("0.64.0"))
		l = MustSucceed(storage.OpenLayer(ctx, newer))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(Stamps(ctx, dir)).To(Equal([]telem.TimeStamp{
			1 * telem.SecondTS,
			2 * telem.SecondTS,
			3 * telem.SecondTS,
			4 * telem.SecondTS,
			5 * telem.SecondTS,
		}))
	})

	It("Should say that a directory on the old storage layout has nothing to repair",
		func(ctx SpecContext) {
			createOld(ctx, dir, "0.63.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)
			Expect(storage.Repair(
				ctx,
				decline,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.63.0",
					LogFileSize: LogFileSize,
				},
			)).Error().To(And(
				MatchError(func(err error) bool {
					return errors.Is(err, errors.ErrUnsupported)
				}, "errors.ErrUnsupported"),
				MatchError(ContainSubstring(
					"nothing to repair: the data directory uses the old storage layout",
				)),
			))
			Expect(asked).To(BeFalse(), "Repair called confirm")
		},
	)

	It("Should return ErrLocked when another process holds the data", func(
		ctx SpecContext,
	) {
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2})
		holder := exec.Command(MustSucceed(os.Executable()))
		holder.Env = append(os.Environ(), holdLockEnv+"="+dir)
		stdin := MustSucceed(holder.StdinPipe())
		stdout := MustSucceed(holder.StdoutPipe())
		Expect(holder.Start()).To(Succeed())
		DeferCleanup(func() {
			Expect(stdin.Close()).To(Succeed())
			Expect(holder.Wait()).To(Succeed())
		})
		Expect(bufio.NewReader(stdout).ReadString('\n')).To(Equal("locked\n"))
		Expect(storage.Repair(ctx, decline, PointerLog(dir))).Error().
			To(MatchError(locked, "storage.ErrLocked"))
		Expect(asked).To(BeFalse(), "Repair called confirm")
	})
})
