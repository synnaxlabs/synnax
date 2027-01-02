// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func TestState(t *testing.T) {
	RegisterFailHandler(Fail)
	SetDefaultEventuallyTimeout(testutil.EventuallyTimeout)
	RunSpecs(t, "State Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// refused matches the error of a log record or a head that breaks a rule of the state.
func refused() types.GomegaMatcher {
	return SatisfyAll(
		MatchError(state.ErrRefused),
		MatchError(ContainSubstring("refused by the state")),
	)
}

// conflict matches the error of a writer open or a commit that reaches stored data.
func conflict() types.GomegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("write conflict")),
	)
}

// held matches the refusal of key that an open, a commit, or a delete gets for the part
// reached of a claim of tr with holders. Only the refusal of a commit is a validation
// error.
func held(
	key uint32,
	tr, reached telem.TimeRange,
	commit bool,
	holders ...any,
) types.GomegaMatcher {
	validation := MatchError(validate.ErrValidation)
	if !commit {
		validation = Not(validation)
	}
	return SatisfyAll(
		MatchError(claim.ErrHeld),
		validation,
		MatchError(ContainSubstring(fmt.Sprintf(
			"channel <%d>: time range %v: held by another writer",
			key,
			reached,
		))),
		WithTransform(func(err error) claim.HeldError {
			h, _ := errors.AsType[claim.HeldError](err)
			return h
		}, SatisfyAll(
			HaveField("TimeRange", tr),
			HaveField("Holders", ConsistOf(holders...)),
		)),
	)
}

// beginDelete begins a delete of the one time from start to end, which no key ends
// early.
// expectParted hands s the head of generation, whose part 7 holds the records of key.
func expectParted(s *state.State, generation uint64, key uint32) {
	GinkgoHelper()
	Expect(s.Parted(
		generation,
		nil,
		[]state.PartRange{{Key: key, Oldest: 7, Newest: 7}},
		[]state.Part{{ID: 7}},
		nil,
		func(uint64) {},
	)).To(Succeed())
}

func beginDelete(
	s *state.State,
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
	clocks ...uint32,
) (*state.Delete, error) {
	times := []telem.TimeRange{{Start: start, End: end}}
	return s.BeginDelete(keys, nil, drops, times, clocks...)
}

// endOf returns the end of the one time that d takes of key.
func endOf(d *state.Delete, key uint32) telem.TimeStamp {
	GinkgoHelper()
	times := d.Times(key)
	Expect(times).To(HaveLen(1))
	return times[0].End
}

// expectEnd checks that a delete of tr from key ends at end for key.
func expectEnd(s *state.State, key uint32, tr telem.TimeRange, end telem.TimeStamp) {
	GinkgoHelper()
	d := MustSucceed(beginDelete(s, []uint32{key}, s.Drops(), tr.Start, tr.End))
	Expect(endOf(d, key)).To(Equal(end))
	Expect(d.Release()).To(Succeed())
}

// expectClaimFrom checks that the claim of an open writer of s on key starts at first.
func expectClaimFrom(
	ctx context.Context,
	s *state.State,
	key uint32,
	first telem.TimeStamp,
) {
	GinkgoHelper()
	Expect(s.OpenWriter(ctx, state.WriterConfig{
		Keys:  []state.WriterKey{{Key: key, DataType: 4}},
		Clock: key,
		Start: telem.TimeStampMax - 1,
	})).Error().To(WithTransform(func(err error) telem.TimeStamp {
		h, _ := errors.AsType[claim.HeldError](err)
		return h.TimeRange.Start
	}, Equal(first)))
}
