// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A delete whose load of parts fails", func() {
	var (
		s *state.State
		// errLoad is the error of each load while failing is set.
		errLoad = errors.New("load failed")
		failing bool
	)
	BeforeEach(func() {
		failing = false
		// user is the record of segment 3 of key 6, on the stamps of clock 5, which
		// part 7 holds and the state does not.
		user := state.Segment{
			ID: 3, Clock: 5, Version: 1, DataType: 4, Sealed: true,
			Length: 12, TailCRC: 3, Part: 7,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
		a := &appended{}
		cfg := config(a)
		cfg.Preload = func(
			_ []state.Preload,
			needs state.Needs,
		) ([]state.Preload, error) {
			if failing {
				return nil, errLoad
			}
			pre := make([]state.Preload, len(needs.Keys))
			for i, key := range needs.Keys {
				ch := s.Channel(key)
				pre[i] = state.Preload{
					Key:       key,
					Parts:     ch.Parts,
					Kills:     ch.Kills,
					UserParts: s.Parts(),
				}
				if key == 5 {
					pre[i].Users = []state.User{{Key: 6, Segment: user}}
				} else {
					pre[i].Segments = []state.Segment{user}
				}
			}
			return pre, nil
		}
		s = MustSucceed(state.Open(cfg, sample(func(d *draft) {
			d.six = []state.Segment{{
				ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 4,
				Pointers: state.NewPointers(pointer(2, 0, 40, 40, 0, 4, 1)),
			}}
		})))
		a.s, a.seq = s, 9
		run(s)
		Expect(s.Parted(
			5,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7}},
			[]state.Part{{ID: 7}},
			nil,
			func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
	})

	It("Should end the delete in Log, so a later delete of its clock begins", func() {
		d := MustSucceed(
			beginDelete(s, []uint32{6}, s.Drops(), 0, 100, 5),
		)
		failing = true
		Expect(d.Log([]*log.Tombstone{{Key: 6, Start: 0, End: 100}})).
			To(MatchError(errLoad))
		failing = false
		begun := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			d, err := beginDelete(s, []uint32{5}, s.Drops(), 0, 100)
			if err == nil {
				err = d.Release()
			}
			begun <- err
		}()
		Eventually(begun).Should(Receive(BeNil()))
	})
})
