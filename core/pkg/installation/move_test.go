// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Move", func() {
	var (
		dir  string
		move installation.Move
	)
	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "state")
		move = installation.Move{
			From:   "/old",
			To:     "/Volumes/Data/Synnax Core",
			Phase:  installation.MovePhaseCopying,
			Copied: 2 * telem.Gigabyte,
			Total:  48 * telem.Gigabyte,
		}
	})

	It("Should read back what WriteMove wrote, with this process and the time", func() {
		Expect(installation.ReadMove(dir)).To(BeNil())
		before := telem.NewTimeStamp(time.Now())
		Expect(installation.WriteMove(dir, move)).To(Succeed())
		read := *MustSucceed(installation.ReadMove(dir))
		Expect(read.Process).To(BeEquivalentTo(os.Getpid()))
		Expect(read.Updated).To(BeNumerically(">=", before))
		move.Process, move.Started, move.Updated = read.Process, read.Started, read.Updated
		Expect(read).To(Equal(move))
	})

	It("Should keep the form that the management tool reads", func() {
		Expect(installation.WriteMove(dir, move)).To(Succeed())
		sample := readSample("move.json")
		folder := MustOpen(os.OpenRoot(dir))
		Expect(folder.WriteFile("move.json", sample, 0o600)).To(Succeed())
		read := MustSucceed(installation.ReadMove(dir))
		Expect(json.Marshal(read)).To(MatchJSON(sample))
	})

	It("Should reject a move with no phase", func() {
		Expect(installation.WriteMove(dir, installation.Move{To: "/new"})).
			To(MatchError(validate.ErrValidation))
	})

	It("Should remove a move, and do nothing without one", func() {
		Expect(installation.WriteMove(dir, move)).To(Succeed())
		Expect(installation.RemoveMove(dir)).To(Succeed())
		Expect(installation.ReadMove(dir)).To(BeNil())
		Expect(installation.RemoveMove(dir)).To(Succeed())
	})

	Describe("CheckData", func() {
		var data string
		BeforeEach(func() { data = filepath.Join(GinkgoT().TempDir(), "disk", "data") })
		beMissing := func() types.GomegaMatcher {
			return SatisfyAll(
				MatchError("the data folder "+data+" is not there"),
				MatchError(func(err error) bool {
					return errors.Is(err, installation.ErrDataMissing)
				}, "ErrDataMissing"),
			)
		}

		It("Should refuse a folder on a disk that is not connected", func() {
			Expect(installation.CheckData(data, nil)).To(beMissing())
		})

		It("Should accept a folder that the Core can make", func() {
			Expect(os.Mkdir(filepath.Dir(data), 0o700)).To(Succeed())
			Expect(installation.CheckData(data, nil)).To(Succeed())
			Expect(installation.CheckData(data, &move)).To(Succeed())
			Expect(data).ToNot(BeAnExistingFile())
		})

		DescribeTable("Should refuse to make the folder in which a move left the data",
			func(phase installation.MovePhase, moved bool) {
				Expect(os.Mkdir(filepath.Dir(data), 0o700)).To(Succeed())
				move.Phase = phase
				if moved {
					move.To = data
				} else {
					move.From = data
				}
				Expect(installation.CheckData(data, &move)).To(beMissing())
				Expect(os.Mkdir(data, 0o700)).To(Succeed())
				Expect(installation.CheckData(data, &move)).To(Succeed())
			},
			Entry("after a move", installation.MovePhaseDone, true),
			Entry("after a power cut at the end of a move",
				installation.MovePhaseSwitching, true),
			Entry("after a failed move", installation.MovePhaseFailed, false),
			Entry("during a move", installation.MovePhaseCopying, false),
		)

		DescribeTable(
			"Should let the Core make its folder when a copy of older data failed",
			func(phase installation.MovePhase) {
				Expect(os.Mkdir(filepath.Dir(data), 0o700)).To(Succeed())
				move.Phase, move.From, move.Older = phase, data, true
				Expect(installation.CheckData(data, &move)).To(Succeed())
				move.From, move.To = move.To, data
				Expect(installation.CheckData(data, &move)).To(beMissing())
			},
			Entry("before the copy", installation.MovePhaseWaiting),
			Entry("after the copy", installation.MovePhaseFailed),
		)

		It("Should let the Core make the old folder again after a move", func() {
			Expect(os.Mkdir(filepath.Dir(data), 0o700)).To(Succeed())
			move.Phase, move.From = installation.MovePhaseDone, data
			Expect(installation.CheckData(data, &move)).To(Succeed())
		})
	})

	DescribeTable("LiveMove and its checks should tell a move that goes on",
		func(phase installation.MovePhase, ended bool) {
			move.Phase = phase
			Expect(move.Ended()).To(Equal(ended))
			Expect(installation.WriteMove(dir, move)).To(Succeed())
			matcher, live := Succeed(), BeNil()
			if !ended {
				live = HaveField("Phase", phase)
				matcher = MatchError(
					"a move of the data to /Volumes/Data/Synnax Core is in progress",
				)
			}
			Expect(installation.LiveMove(dir)).To(live)
			Expect(installation.CheckMove(dir)).To(matcher)
			By("Letting the Core start until the move needs it stopped")
			if phase != installation.MovePhaseSwitching {
				matcher = Succeed()
			}
			Expect(installation.CheckSwitch(dir)).To(matcher)
		},
		Entry("one that waits", installation.MovePhaseWaiting, false),
		Entry("one that copies", installation.MovePhaseCopying, false),
		Entry("one that switches", installation.MovePhaseSwitching, false),
		Entry("one that is done", installation.MovePhaseDone, true),
		Entry("one that failed", installation.MovePhaseFailed, true),
	)

	It("Should not count a move whose process is gone", func() {
		move.Phase = installation.MovePhaseSwitching
		Expect(installation.WriteMove(dir, move)).To(Succeed())
		Expect(MustSucceed(installation.ReadMove(dir)).Live()).To(BeTrue())
		move.Process, move.Started = uint32(os.Getpid()), 1
		folder := MustOpen(os.OpenRoot(dir))
		Expect(folder.WriteFile("move.json", MustSucceed(json.Marshal(move)), 0o600)).
			To(Succeed())
		Expect(MustSucceed(installation.ReadMove(dir)).Live()).To(BeFalse())
		Expect(installation.LiveMove(dir)).To(BeNil())
		Expect(installation.CheckMove(dir)).To(Succeed())
		Expect(installation.CheckSwitch(dir)).To(Succeed())
	})

	It("Should find no move in a new folder", func() {
		Expect(installation.CheckMove(dir)).To(Succeed())
	})
})
