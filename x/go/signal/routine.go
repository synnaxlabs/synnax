// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signal

import (
	"context"
	"fmt"
	"runtime/pprof"
	"strconv"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"go.uber.org/zap"
)

type RoutineOption func(r *routineOptions)

type RoutineInfo struct {
	// FailureReason is the error that caused the routine to exit.
	FailureReason error
	// Key is a unique identifier for the routine within the parent context.
	Key string
	// ContextKey is the key of the context that the routine is running in.
	ContextKey string
	// State is the current state of the routine.
	State RoutineState
}

func (r RoutineInfo) PrettyString() string {
	return fmt.Sprintf(
		`
Keys: %s
ContextKey: %s
State: %s
FailureReason: %s,
`, r.Key, r.ContextKey, r.State, r.FailureReason,
	)
}

type (
	RoutineState  uint8
	panicPolicy   uint8
	contextPolicy uint8
)

//go:generate go tool stringer -type=RoutineState
const (
	RoutineStateStarting RoutineState = iota
	RoutineStateRunning
	RoutineStateStopping
	RoutineStateExited
	RoutineStateFailed
	RoutineStateContextCanceled
	RoutineStatePanicked
)

//go:generate go tool stringer -type=panicPolicy
const (
	propagatePanic panicPolicy = iota
	recoverNoErr
	recoverErr
)

const (
	cancelOnExit contextPolicy = iota + 1
	cancelOnFail
)

// Defer attaches the provided function f to the routine. The function will be executed
// on routine exit in LIFO style.
func Defer(f func(), opts ...RoutineOption) RoutineOption {
	o := newRoutineOptions(opts)
	return func(r *routineOptions) {
		r.deferrals = append(
			r.deferrals,
			deferral{key: o.key, f: func() error { f(); return nil }},
		)
	}
}

// DeferErr attaches the provided function f to the routine. The function will be
// executed on routine exit in LIFO style. If the function returns a non-nil error, the
// routine will fail.
func DeferErr(f func() error, opts ...RoutineOption) RoutineOption {
	o := newRoutineOptions(opts)
	return func(r *routineOptions) {
		r.deferrals = append(r.deferrals, deferral{key: o.key, f: f})
	}
}

// WithKey attaches a key to identify the routine.
func WithKey(
	key string,
) RoutineOption {
	return func(r *routineOptions) { r.key = key }
}

// WithKeyf attaches a formatted string to identify the routine.
func WithKeyf(format string, args ...any) RoutineOption {
	return func(r *routineOptions) {
		r.key = fmt.Sprintf(format, args...)
	}
}

type deferral struct {
	f   func() error
	key string
}

// RecoverWithErrOnPanic instructs the goroutine to recover if it panics, and fail with
// the panic as an error. Setting RecoverWithErrOnPanic will override a previously set
// panic policy.
func RecoverWithErrOnPanic() RoutineOption {
	return func(r *routineOptions) {
		r.panicPolicy = recoverErr
	}
}

// RecoverWithoutErrOnPanic instructs the goroutine to recover if it panics, and exit
// without error. Setting RecoverWithoutErrOnPanic will override a previously set panic
// policy.
func RecoverWithoutErrOnPanic() RoutineOption {
	return func(r *routineOptions) {
		r.panicPolicy = recoverNoErr
	}
}

// WithBaseRetryInterval sets how long the routine waits before its first restart after
// a panic. It applies with WithRetryOnPanic. (Default: 1 second).
func WithBaseRetryInterval(interval time.Duration) RoutineOption {
	return func(r *routineOptions) { r.breakerCfg.BaseInterval = interval }
}

// WithRetryOnPanic attempts to recover from a panicking goroutine and restarts it. If
// an argument is passed into it, it retries at most that many times and exits with an
// error if it panics on its last attempt. If at any retry the goroutine exits with or
// without error, the goroutine exits and no longer attempts to restart.
func WithRetryOnPanic(maxRetries ...int) RoutineOption {
	return func(r *routineOptions) {
		if len(maxRetries) == 0 {
			r.breakerCfg.MaxRetries = breaker.InfiniteRetries
		} else {
			r.breakerCfg.MaxRetries = maxRetries[0]
		}
		r.useBreaker = true
		r.panicPolicy = recoverErr
	}
}

// CancelOnFail instructs the goroutine to cancel upon failing (error).
func CancelOnFail() RoutineOption {
	return func(r *routineOptions) {
		r.contextPolicy = cancelOnFail
	}
}

type routineOptions struct {
	// key is a unique identifier for the routine. If no key is provided signal will
	// automatically generate a unique key.
	key string
	// deferrals is a list of functions to be called on routine exit in reverse
	// order.
	deferrals []deferral
	// contextPolicy defines if the routine should cancel the context after exiting.
	contextPolicy contextPolicy
	panicPolicy   panicPolicy
	// useBreaker determines whether a breaker is used in this routine to attempt to
	// restart on panic.
	useBreaker bool
	// breakerCfg is used to direct control flow in the case where the routine panics.
	breakerCfg breaker.Config
	// callerSkip is the number of stack frames to skip when logging.
	callerSkip int
}

type routine struct {
	span  alamos.Span
	ctx   *core
	L     *alamos.Logger
	state struct {
		// err is the error that cause the routine to exit.
		err   error
		state RoutineState
	}
	breaker breaker.Breaker
	routineOptions
}

func (r *routine) info() RoutineInfo {
	return RoutineInfo{
		Key:           r.key,
		State:         r.state.state,
		FailureReason: r.state.err,
	}
}

func (r *routine) runPrelude() (ctx context.Context, err error) {
	r.ctx.mu.Lock()
	defer r.ctx.mu.Unlock()

	if r.key == "" {
		r.key = "anonymous_" + strconv.Itoa(len(r.ctx.mu.routines))
	}

	r.ctx.mu.routines = append(r.ctx.mu.routines, r)
	r.ctx.mu.live++
	// A routine runs even when the context is already canceled, since it may own
	// resources that only it releases.
	r.state.state = RoutineStateStarting

	r.ctx.L.Debug("starting routine", r.zapFields()...)
	ctx, r.span = r.ctx.T.Prod(r.ctx, r.path())

	if r.useBreaker {
		if r.breaker, err = breaker.NewBreaker(r.breakerCfg); err != nil {
			return nil, err
		}
	}
	return ctx, nil
}

// runPostlude decides the state of the goroutine upon exiting and combines err with
// any errors from deferred functions.
func (r *routine) runPostlude(err error) error {
	r.ctx.mu.Lock()
	r.ctx.L.Debug("stopping routine", r.zapFields()...)
	r.state.state = RoutineStateStopping
	r.ctx.mu.Unlock()

	var deferErr, deferCtxErr error
	for i := range r.deferrals {
		dErr := r.deferrals[len(r.deferrals)-i-1].f()
		if failure := withoutContextErrors(dErr); failure != nil {
			deferErr = errors.Combine(deferErr, failure)
		} else if dErr != nil {
			deferCtxErr = errors.Combine(deferCtxErr, dErr)
		}
	}
	// Is does not see a secondary error, so a deferral failure must lead a context
	// error, else callers skip it as a cancellation.
	if err == nil || isContextError(err) {
		err = errors.Combine(deferErr, errors.Combine(err, deferCtxErr))
	} else {
		err = errors.Combine(err, errors.Combine(deferErr, deferCtxErr))
	}

	r.ctx.mu.Lock()
	defer r.ctx.mu.Unlock()

	if err != nil {
		err = r.span.Error(err, context.Canceled)
		// Only non-context errors are considered failures.
		if isContextError(err) {
			r.state.state = RoutineStateContextCanceled
		} else {
			r.state.state = RoutineStateFailed
			r.state.err = err
			r.ctx.L.Error("routine failed", r.zapFields()...)
			r.ctx.L.Debugf(
				routineFailedFormat,
				r.key,
				r.state.err,
				r.ctx.routineDiagnostics(),
			)
		}
		if r.contextPolicy == cancelOnFail {
			r.ctx.cancel()
		}
	} else {
		r.state.state = RoutineStateExited
	}

	if r.contextPolicy == cancelOnExit {
		r.ctx.cancel()
	}

	r.span.End()

	r.ctx.mu.live--
	r.ctx.maybeStop()

	r.ctx.L.Debug("routine stopped", r.zapFields()...)

	return err
}

func isContextError(err error) bool {
	return errors.IsAny(err, context.Canceled, context.DeadlineExceeded)
}

// withoutContextErrors returns err without the members of a join that match a context
// error, or nil when err holds only context errors. Is matches a join when any member
// matches, so a failure joined with a context error would count as a cancellation.
func withoutContextErrors(err error) error {
	if !isContextError(err) {
		return err
	}
	members := errors.UnwrapMulti(err)
	kept := make([]error, len(members))
	for i, m := range members {
		kept[i] = withoutContextErrors(m)
	}
	return errors.Join(kept...)
}

func (r *routine) maybeRecover(panicReason any) error {
	r.ctx.mu.Lock()
	defer r.ctx.mu.Unlock()

	zapFields := []zap.Field{
		zap.Stringer("recovery_strategy", r.panicPolicy),
	}
	if err, ok := panicReason.(error); ok {
		zapFields = append(zapFields, zap.Error(err))
	}
	r.ctx.L.Error("routine panicked", zapFields...)
	r.ctx.L.Debugf(routineFailedFormat, r.key, panicReason, r.ctx.routineDiagnostics())
	fault.Guard{}.Check(panicReason)

	switch r.panicPolicy {
	case propagatePanic:
		r.state.state = RoutineStatePanicked
		if err, ok := panicReason.(error); ok {
			r.state.err = r.span.Error(err)
		}
		r.span.End()
		panic(panicReason)
	case recoverErr:
		r.state.state = RoutineStateFailed
		if err, ok := panicReason.(error); ok {
			return errors.Wrapf(err, "routine %s recovered", r.key)
		}
		return errors.Newf("%s", panicReason)
	case recoverNoErr:
		r.state.state = RoutineStateExited
		return nil
	default:
		msg := fmt.Sprintf("unknown panic policy %v", r.panicPolicy)
		r.ctx.L.DPanic(msg)
		return errors.New(msg)
	}
}

func (r *routine) zapFields() []zap.Field {
	opts := []zap.Field{
		zap.String("key", r.path()),
		zap.Stringer("state", r.state.state),
		zap.Strings("running", r.ctx.unsafeRunningKeys()),
		zap.Error(r.state.err),
	}
	deferralKeys := make([]string, len(r.deferrals))
	for i, def := range r.deferrals {
		if def.key != "" {
			deferralKeys[i] = def.key
		}
	}
	if len(deferralKeys) > 0 {
		opts = append(opts, zap.Strings("deferrals", deferralKeys))
	}
	return opts
}

func (r *routine) path() string {
	insP := r.ctx.Meta.Path
	if len(insP) > 0 {
		return insP + "." + r.key
	}
	return r.key
}

func (r *routine) goRun(f func(context.Context) error) {
	ctx, err := r.runPrelude()
	if err != nil {
		r.ctx.internal.Go(func() error { return r.runPostlude(err) })
		return
	}
	pprof.Do(ctx, pprof.Labels("routine", r.path()), func(ctx context.Context) {
		r.ctx.mu.Lock()
		r.state.state = RoutineStateRunning
		r.ctx.mu.Unlock()

		r.ctx.internal.Go(func() (err error) {
			for {
				recovered := false
				func() {
					defer func() {
						if e := recover(); e != nil {
							recovered = true
							err = r.maybeRecover(e)
						}
					}()
					err = f(ctx)
				}()
				if !recovered || !r.useBreaker || !r.breaker.Wait(ctx) {
					break
				}
				r.ctx.mu.Lock()
				r.state.state = RoutineStateRunning
				r.ctx.mu.Unlock()
			}
			// When a breaker-managed routine exits its retry loop and the context is
			// cancelled, always report the context error. This ensures deterministic
			// behavior regardless of whether the cancellation landed during the
			// breaker wait or during a re-execution of f.
			if r.useBreaker && r.ctx.Err() != nil {
				err = r.ctx.Err()
			}
			err = r.runPostlude(err)
			return err
		})
	})
}

func newRoutine(c *core, opts []RoutineOption) *routine {
	r := &routine{
		ctx:            c,
		L:              c.L,
		routineOptions: newRoutineOptions(opts),
	}
	if r.callerSkip > 0 {
		r.L = c.L.WithOptions(zap.AddCallerSkip(r.callerSkip))
	}
	return r
}

func newRoutineOptions(opts []RoutineOption) routineOptions {
	o := routineOptions{}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

const routineFailedFormat = `
----------------------------- FAILURE DIAGNOSTICS ------------------------------

key: %s

--------------------------------- ERROR ----------------------------------------

%v

-------------------------------- ROUTINES --------------------------------------
%s

----------------------------- END DIAGNOSTICS ----------------------------------
`
