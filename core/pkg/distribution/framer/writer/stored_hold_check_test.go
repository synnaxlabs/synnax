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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// In core/v0.62.0 a writer whose open failed left nothing open on its channels, so a
// delete of them went ahead.
var _ = Describe("Check: a failed open leaves its channels free to delete", func() {
	var (
		db   *testDB
		keys channel.Keys
	)
	BeforeEach(func(spec SpecContext) {
		db = mustOpenDBOnFS(context.WithoutCancel(spec), fs.NewMem())
		keys = channel.Keys{channel.Key(db.createStored(spec, telem.Int64T))}
	})
	config := func(name string, auth control.Authority) writer.Config {
		return writer.Config{
			ControlSubject: control.Subject{Key: name, Name: name},
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
			Sync:           new(true),
		}
	}

	It(
		"Should release the hold when the Cesium open fails",
		func(spec SpecContext) {
			stored := MustSucceed(
				db.svc.Open(context.WithoutCancel(spec), config("s", 5)),
			)
			Expect(stored.Write(clockedFrame(stored, keys, 10, 11))).To(BeTrue())
			MustSucceed2(stored.Commit())
			Expect(stored.Close()).To(Succeed())
			Expect(
				db.svc.Open(context.WithoutCancel(spec), config("a", 5)),
			).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("overlaps with existing data")),
			))
			release := MustSucceed(db.svc.ClaimDelete(keys))
			release()
		},
	)

	It(
		"Should release the hold when a gate refuses the open",
		func(spec SpecContext) {
			holder := MustSucceed(
				db.svc.Open(context.WithoutCancel(spec), config("h", 9)),
			)
			cfg := config("a", 5)
			cfg.ErrOnUnauthorized = new(true)
			Expect(db.svc.Open(context.WithoutCancel(spec), cfg)).Error().
				To(MatchError(control.ErrUnauthorized))
			Expect(holder.Close()).To(Succeed())
			release := MustSucceed(db.svc.ClaimDelete(keys))
			release()
		},
	)
})
