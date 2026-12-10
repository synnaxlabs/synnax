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
	"fmt"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func TestState(t *testing.T) {
	RegisterFailHandler(Fail)
	// The race build on a loaded CI runner can stall background work past 1 s.
	SetDefaultEventuallyTimeout(10 * time.Second)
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
