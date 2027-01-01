// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package crash_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// violation returns the error of a run of cfg.
func violation(ctx context.Context, cfg crash.Config) error {
	_, err := crash.Run(ctx, cfg)
	return err
}

var profiles = map[string]crash.Profile{
	"Strict":             crash.Strict,
	"Partial":            crash.Partial,
	"SyncErrors":         crash.SyncErrors,
	"FullDisk":           crash.FullDisk,
	"OneTimeReadFaults":  crash.OneTimeReadFaults,
	"OldCorruption":      crash.OldCorruption,
	"NewCorruption":      crash.NewCorruption,
	"Mixed":              crash.Mixed,
	"RepeatedReadFaults": crash.RepeatedReadFaults,
}

// runRef runs the harness on a reference engine with the bugs b.
func runRef(
	ctx context.Context,
	b bugs,
	profile crash.Profile,
	runKey uint64,
) (crash.Result, error) {
	return crash.Run(ctx, crash.Config{
		RunKey:  runKey,
		Open:    openRefLog(b),
		Corrupt: func(err error) bool { return errors.Is(err, errCorrupt) },
		Commits: 40,
		Stride:  1,
		Profile: profile,
	})
}

// run returns the error of runRef.
func run(ctx context.Context, b bugs, profile crash.Profile, runKey uint64) error {
	_, err := runRef(ctx, b, profile, runKey)
	return err
}

// broke returns the rule that err says an engine broke.
func broke(err error) crash.Rule {
	GinkgoHelper()
	var v *crash.Violation
	Expect(errors.As(err, &v)).To(BeTrue(), "no violation: %v", err)
	return v.Rule
}

var _ = Describe("Run", func() {
	Describe("Reference engine", func() {
		for name, profile := range profiles {
			It("Should hold under "+name+", and check a recovery in full",
				func(ctx SpecContext) {
					var total crash.Result
					for runKey := range uint64(32) {
						result, err := runRef(ctx, bugs{}, profile, runKey)
						Expect(err).ToNot(HaveOccurred(), "run key %d", runKey)
						total.Recoveries += result.Recoveries
						total.Refusals += result.Refusals
						total.Losses += result.Losses
						total.ReadFaults += result.ReadFaults
					}
					GinkgoWriter.Printf("%s: %+v\n", name, total)
					full := total.Recoveries - total.Refusals - total.Losses
					Expect(full).To(BeNumerically(">", 0))
					faults := Equal(0)
					if profile == crash.OneTimeReadFaults ||
						profile == crash.RepeatedReadFaults || profile == crash.Mixed {
						faults = BeNumerically(">", 0)
					}
					Expect(total.ReadFaults).To(faults)
				},
			)
		}
	})

	// Each entry keeps a run key that caught its bug.
	DescribeTable(
		"Should catch an engine that",
		func(
			ctx SpecContext,
			b bugs,
			profile crash.Profile,
			runKey uint64,
			rule crash.Rule,
		) {
			Expect(broke(run(ctx, b, profile, runKey))).To(Equal(rule))
		},
		Entry("skips a directory sync",
			bugs{dirSyncSkipped: true}, crash.Strict, uint64(0), crash.R1),
		Entry("acks before the log sync",
			bugs{ackedBeforeSync: true}, crash.Strict, uint64(0), crash.R1),
		Entry("trusts a retried fsync",
			bugs{retriedSyncTrusted: true}, crash.SyncErrors, uint64(0), crash.R1),
		Entry("truncates on any checksum error",
			bugs{cutOnAnyError: true}, crash.OldCorruption, uint64(0), crash.R1),
		Entry("skips the checksum on read",
			bugs{checksumSkipped: true}, crash.OneTimeReadFaults, uint64(0), crash.R2),
		Entry("skips a bad record and goes on",
			bugs{badRecordSkipped: true}, crash.Partial, uint64(0), crash.R3),
		Entry("refuses a torn tail",
			bugs{tornTailRefused: true}, crash.Partial, uint64(0), crash.R4),
		Entry("ignores a failed write",
			bugs{writeErrorIgnored: true}, crash.FullDisk, uint64(1), crash.R1),
		Entry("trusts the retry of a read with no checksum",
			bugs{retryTrusted: true}, crash.RepeatedReadFaults, uint64(1), crash.R2),
		Entry("reads a bad slot a second time only once in a recovery",
			bugs{retryRationed: true}, crash.RepeatedReadFaults, uint64(4), crash.R1),
		Entry("reads a bad slot a second time only once in a recovery, and refuses",
			bugs{retryRationed: true}, crash.RepeatedReadFaults, uint64(9), crash.R4),
		Entry(
			"retries the header and the body of a slot together, with one fault on each",
			bugs{
				partsRetriedTogether: true,
			},
			crash.RepeatedReadFaults,
			uint64(10),
			crash.R1,
		),
	)

	It("Should catch a whole-slot retry only through clusters of one fault",
		func(ctx SpecContext) {
			Expect(
				run(
					ctx,
					bugs{partsRetriedTogether: true},
					crash.RepeatedReadFaults,
					10,
				),
			).
				To(MatchError(MatchRegexp(`, 1 in one cluster:`)))
			for runKey := range uint64(32) {
				Expect(
					run(
						ctx,
						bugs{partsRetriedTogether: true},
						crash.OneTimeReadFaults,
						runKey,
					),
				).
					To(Succeed(), "run key %d", runKey)
			}
		},
	)

	It("Should pass an engine that trusts its retry under OneTimeReadFaults",
		func(ctx SpecContext) {
			for runKey := range uint64(32) {
				Expect(
					run(ctx, bugs{retryTrusted: true}, crash.OneTimeReadFaults, runKey),
				).
					To(Succeed(), "run key %d", runKey)
			}
		},
	)

	It("Should give the same violation for the same run key", func(ctx SpecContext) {
		b := bugs{badRecordSkipped: true}
		first := run(ctx, b, crash.Partial, 7)
		Expect(broke(first)).To(Equal(crash.R3))
		Expect(run(ctx, b, crash.Partial, 7)).To(MatchError(first.Error()))
		Expect(run(ctx, b, crash.Partial, 8)).ToNot(MatchError(first.Error()))
	})

	DescribeTable("Should fail a config that",
		func(ctx SpecContext, field string, change func(cfg *crash.Config)) {
			cfg := crash.Config{
				Open:    openRefLog(bugs{}),
				Commits: 1,
				Stride:  1,
				Profile: crash.Strict,
			}
			change(&cfg)
			err := violation(ctx, cfg)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(field)))
		},
		Entry("has no Open", "open", func(cfg *crash.Config) { cfg.Open = nil }),
		Entry("has no commit", "commits", func(cfg *crash.Config) { cfg.Commits = 0 }),
		Entry("has no stride", "stride", func(cfg *crash.Config) { cfg.Stride = 0 }),
		Entry("has no profile", "profile", func(cfg *crash.Config) { cfg.Profile = 0 }),
		Entry("has an unknown profile", "profile",
			func(cfg *crash.Config) { cfg.Profile = 10 }),
		Entry("has one commit under Mixed", "must be at least 2 under Mixed",
			func(cfg *crash.Config) { cfg.Profile = crash.Mixed }),
	)

	Describe("Audit", func() {
		It("Should audit each recovery", func(ctx SpecContext) {
			result, calls := MustSucceed2(runAudited(ctx, nil, always))
			Expect(calls).To(Equal(result.Recoveries))
		})

		// Each image gets a first recovery and then a second, after a crash in the
		// first, so the odd calls of Audit are first recoveries.
		DescribeTable("Should break R5 on a failed audit",
			func(ctx SpecContext, fails func(call int) bool) {
				_, _, err := runAudited(ctx, errors.New("taco"), fails)
				var v *crash.Violation
				Expect(errors.As(err, &v)).To(BeTrue(), "no violation: %v", err)
				Expect(v.Rule).To(Equal(crash.R5))
				Expect(v.Detail).To(Equal("the audit failed: taco"))
			},
			Entry("in a first recovery", func(call int) bool { return call%2 == 1 }),
			Entry("in a second recovery", func(call int) bool { return call%2 == 0 }),
		)
	})

	Describe("Workload", func() {
		It("Should stop the workload when a rule breaks", func(ctx SpecContext) {
			Expect(workloadCause(ctx, false)).
				To(MatchError(ContainSubstring("broke a rule")))
		})
		It("Should not stop an exhaustive workload when a rule breaks",
			func(ctx SpecContext) {
				Expect(workloadCause(ctx, true)).To(Succeed())
			})
	})

	Describe("End of the context", func() {
		It("Should fail the run with the panic of a recovery whose engine sees the "+
			"context end", func(ctx SpecContext) {
			runCtx, cancel := context.WithCancelCause(ctx)
			DeferCleanup(func() { cancel(nil) })
			ended := errors.New("ended")
			var opens atomic.Int32
			Expect(violation(runCtx, crash.Config{
				Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
					// The second open is the first recovery. It ends the context of
					// the run while the engine starts a goroutine that runs until
					// GoRun panics, so GoRun never sees it settle.
					if opens.Add(1) == 2 {
						cancel(ended)
						var released atomic.Bool
						defer released.Store(true)
						if err := GoRun(ctx, spinUntil(&released))(); err != nil {
							return nil, err
						}
					}
					return openPlainLog(plainOpts{})(ctx, fs)
				},
				Commits: 4,
				Stride:  1,
				Profile: crash.Strict,
			})).To(SatisfyAll(
				MatchError(ContainSubstring("crash: a check panicked")),
				MatchError(ContainSubstring("context ended with ended")),
			))
		})

		It("Should keep the violation that the run found before a check panicked",
			func(ctx SpecContext) {
				var opens atomic.Int32
				calls := 0
				err := violation(ctx, crash.Config{
					Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
						// The first open is the workload, whose commits fail once its
						// ctx ends. The audits break a rule from the third on, after
						// the first image, and the sixth open panics.
						n := opens.Add(1)
						if n == 6 {
							panic("taco")
						}
						e, err := openPlainLog(plainOpts{})(ctx, fs)
						if err != nil {
							return nil, err
						}
						if n == 1 {
							return ctxCommits{e}, nil
						}
						return audited{
							Engine: e,
							err:    errors.New("taco"),
							fails:  func(call int) bool { return call >= 3 },
							calls:  &calls,
						}, nil
					},
					Commits:    4,
					Stride:     1,
					Profile:    crash.Strict,
					Exhaustive: true,
				})
				Expect(broke(err)).To(Equal(crash.R5))
			})
	})

	Describe("Exhaustive", func() {
		It(
			"Should check each crash image and list each violation",
			func(ctx SpecContext) {
				calls := 0
				result, err := crash.Run(ctx, crash.Config{
					Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
						e, err := openPlainLog(plainOpts{})(ctx, fs)
						if err != nil {
							return nil, err
						}
						return audited{
							Engine: e,
							err:    errors.New("taco"),
							fails:  always,
							calls:  &calls,
						}, nil
					},
					Commits:    4,
					Stride:     1,
					Profile:    crash.Strict,
					Exhaustive: true,
				})
				var v *crash.Violation
				Expect(errors.As(err, &v)).To(BeTrue(), "no violation: %v", err)
				Expect(result.Recoveries).To(BeNumerically(">", 1))
				Expect(result.Violations).To(HaveLen(result.Recoveries))
				Expect(result.Violations[0]).To(Equal(*v))
				for i, got := range result.Violations {
					Expect(got.Rule).To(Equal(crash.R5))
					if i > 0 {
						Expect(
							got.Event,
						).To(BeNumerically(">", result.Violations[i-1].Event))
					}
				}
			},
		)

		It("Should list the violations in the order of their events, and return the "+
			"earliest", func(ctx SpecContext) {
			result, err := crash.Run(ctx, crash.Config{
				Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
					e, err := openPlainLog(plainOpts{})(ctx, fs)
					if err != nil {
						return nil, err
					}
					return dropFirst{Engine: e}, nil
				},
				Commits:    4,
				Stride:     1,
				Profile:    crash.Strict,
				Exhaustive: true,
			})
			var v *crash.Violation
			Expect(errors.As(err, &v)).To(BeTrue(), "no violation: %v", err)
			Expect(v.Event).To(BeZero())
			Expect(result.Violations[0]).To(Equal(*v))
			Expect(
				slices.IsSortedFunc(result.Violations, func(a, b crash.Violation) int {
					return a.Event - b.Event
				}),
			).To(BeTrue())
		})

		It("Should list no violation in a run that is not exhaustive",
			func(ctx SpecContext) {
				result, _, err := runAudited(ctx, errors.New("taco"), always)
				Expect(err).To(MatchError(ContainSubstring("the audit failed: taco")))
				Expect(result.Violations).To(BeEmpty())
			},
		)
	})

	Describe("Writeback", func() {
		It("Should keep each Durable commit that a writeback made durable",
			func(ctx SpecContext) {
				Expect(violation(ctx, crash.Config{
					Open:    openPlainLog(plainOpts{writeback: true}),
					Commits: 20,
					Stride:  1,
					Profile: crash.Strict,
				})).To(Succeed())
			},
		)

		It("Should fail on an FS that Run did not give", func() {
			Expect(crash.Writeback(MustSucceed(fault.New(fault.Config{})))).
				To(MatchError("crash: writeback needs the FS of the workload"))
		})

		DescribeTable("Should fail under a profile that places durable bytes by Sync",
			func(ctx SpecContext, profile crash.Profile) {
				Expect(violation(ctx, crash.Config{
					Open:    openPlainLog(plainOpts{writeback: true}),
					Commits: 20,
					Stride:  1,
					Profile: profile,
				})).To(MatchError(ContainSubstring(
					"crash: writeback under OldCorruption, NewCorruption, or " +
						"RepeatedReadFaults",
				)))
			},
			Entry("OldCorruption", crash.OldCorruption),
			Entry("NewCorruption", crash.NewCorruption),
			Entry("RepeatedReadFaults", crash.RepeatedReadFaults),
		)
	})

	It("Should catch a skipped checksum on a disk of one block", func(ctx SpecContext) {
		rules := set.New[crash.Rule]()
		for runKey := range uint64(32) {
			err := violation(ctx, crash.Config{
				RunKey:  runKey,
				Open:    openRefLog(bugs{checksumSkipped: true}),
				Commits: 2,
				Stride:  1,
				Profile: crash.OneTimeReadFaults,
			})
			// A run whose two commits never became durable has nothing to read.
			if err != nil &&
				!strings.Contains(err.Error(), "crash: no fault of the profile fired") {
				rules.Add(broke(err))
			}
		}
		Expect(rules.Slice()).To(ConsistOf(crash.R2))
	})
})

// audited is an engine whose Audit counts its calls, and returns err on each call for
// which fails is true.
type audited struct {
	crash.Engine
	err   error
	fails func(call int) bool
	calls *int
}

func (a audited) Audit(context.Context) error {
	*a.calls++
	if a.fails(*a.calls) {
		return a.err
	}
	return nil
}

// runAudited runs the harness under Strict on a plain log whose Audit returns audit on
// each call for which fails is true, and returns the count of Audit calls.
func runAudited(
	ctx context.Context,
	audit error,
	fails func(call int) bool,
) (crash.Result, int, error) {
	calls := 0
	result, runErr := crash.Run(ctx, crash.Config{
		Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
			e, err := openPlainLog(plainOpts{})(ctx, fs)
			if err != nil {
				return nil, err
			}
			return audited{Engine: e, err: audit, fails: fails, calls: &calls}, nil
		},
		Commits: 4,
		Stride:  1,
		Profile: crash.Strict,
	})
	return result, calls, runErr
}

// workloadCause runs the harness on an engine whose audit fails in each recovery, and
// returns the cause of the ctx of the workload when the workload closes.
func workloadCause(ctx context.Context, exhaustive bool) error {
	GinkgoHelper()
	var (
		opened bool
		calls  int
		cause  error
	)
	_, err := crash.Run(ctx, crash.Config{
		Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
			// The open of the workload changes the disk, so recoveries open before it
			// returns.
			workload := !opened
			opened = true
			e, err := openPlainLog(plainOpts{})(ctx, fs)
			if err != nil {
				return nil, err
			}
			if !workload {
				return audited{
					Engine: e,
					err:    errors.New("taco"),
					fails:  always,
					calls:  &calls,
				}, nil
			}
			return watched{Engine: e, ctx: ctx, cause: &cause}, nil
		},
		Commits:    4,
		Stride:     1,
		Profile:    crash.Strict,
		Exhaustive: exhaustive,
	})
	Expect(broke(err)).ToNot(BeZero())
	return cause
}

// spinUntil returns a run that spins without parking until released is true.
func spinUntil(released *atomic.Bool) func(context.Context) error {
	return func(context.Context) error {
		for !released.Load() {
		}
		return nil
	}
}

// ctxCommits is an engine whose Commit fails once its ctx ends.
type ctxCommits struct{ crash.Engine }

func (c ctxCommits) Commit(
	ctx context.Context,
	r crash.Record,
	want crash.Ack,
) (crash.Ack, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return c.Engine.Commit(ctx, r, want)
}

// watched is an engine that records the cause of its ctx when it closes.
type watched struct {
	crash.Engine
	ctx   context.Context
	cause *error
}

func (w watched) Close(ctx context.Context) error {
	*w.cause = context.Cause(w.ctx)
	return w.Engine.Close(ctx)
}

// dropFirst is an engine whose every read loses its first record.
type dropFirst struct{ crash.Engine }

func (d dropFirst) Recovered(ctx context.Context) ([]crash.Record, error) {
	records, err := d.Engine.Recovered(ctx)
	if len(records) > 0 {
		records = records[1:]
	}
	return records, err
}

// always fails each call of Audit.
func always(int) bool { return true }

// BenchmarkRun measures one pass of 200 commits on the reference engine, with a crash
// image and a recovery after each disk change.
func BenchmarkRun(b *testing.B) {
	cfg := crash.Config{
		Open:    openRefLog(bugs{}),
		Commits: 200,
		Stride:  1,
		Profile: crash.Strict,
	}
	for b.Loop() {
		if err := violation(b.Context(), cfg); err != nil {
			b.Fatal(err)
		}
	}
}
