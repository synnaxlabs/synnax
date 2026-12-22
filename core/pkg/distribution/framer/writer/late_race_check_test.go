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
	"fmt"
	"math/rand/v2"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a writer that writes while another one takes control", func() {
	// The other writer opens and closes and writes nothing, and the stamps rise, so no
	// sample is late.
	DescribeTable("Should not fail",
		func(ctx SpecContext, skips, now bool) {
			const tries = 400
			rng := rand.New(rand.NewPCG(8219, 1))
			var failed []string
			for try := range tries {
				db := mustOpenLogDBOnFS(ctx, fs.NewMem())
				m := newLateModel(ctx, db, uint64(try))
				keys := channel.Keys{m.clock, m.data[0], m.data[1]}
				arc := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Authorities:    []control.Authority{100},
					SkipsLate:      &skips,
				}))
				base := int64(10)
				if now {
					base = int64(telem.Now()/telem.SecondTS) + 1
				}
				done := make(chan error, 1)
				wait := time.Duration(rng.IntN(300)) * time.Microsecond
				go func() {
					time.Sleep(wait)
					var err error
					for i := range int64(20) {
						if _, err = arc.Write(m.frame(keys, []int64{base + i})); err != nil {
							err = errors.Wrapf(err, "write %d", i)
							break
						}
					}
					done <- err
				}()
				start := base + 100
				opens := 0
				var err error
				for open := true; open; {
					select {
					case err = <-done:
						open = false
						continue
					default:
					}
					otherKeys := [...]channel.Keys{
						keys, {m.clock, m.data[0]}, {m.data[1]},
					}[opens%3]
					opens++
					name := fmt.Sprintf("other %d", opens)
					w := MustSucceed(db.svc.Open(
						context.WithoutCancel(ctx),
						writer.Config{
							ControlSubject: control.Subject{Key: name, Name: name},
							Keys:           otherKeys,
							Start:          telem.TimeStamp(start) * telem.SecondTS,
							Authorities:    []control.Authority{200},
							SkipsLate:      &skips,
						},
					))
					Expect(w.Close()).To(Succeed())
				}
				if err != nil {
					failed = append(failed, fmt.Sprintf("try %d, %d opens: %+v", try, opens, err))
				} else {
					Expect(arc.Close()).To(Succeed())
				}
			}
			Expect(len(failed)).To(BeZero(), "%d of %d tries, first: %s", len(failed),
				tries, append(failed, "none")[0])
		},
		Entry("with the option, stamps before the start", true, false),
		Entry("without the option, stamps before the start", false, false),
		Entry("with the option, stamps after the start", true, true),
		Entry("without the option, stamps after the start", false, true),
	)
})
