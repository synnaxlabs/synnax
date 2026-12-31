// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/readback"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// readBackCommandType is the type of the command that brings back the samples that the
// other Core holds and this one does not.
const readBackCommandType = "read_back"

// exec runs the commands of the task other than start and stop.
func (t *copyTask) exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	if cmd.Type != readBackCommandType {
		return nil, driver.ErrUnsupportedCommand
	}
	var args ReadBackArgs
	if err := cmd.Args.Unmarshal(&args); err != nil {
		return nil, err
	}
	if args.TimeRange == nil {
		t.progress.stopBack(ctx, t.task.Key)
		return nil, nil
	}
	if args.TimeRange.Start >= args.TimeRange.End {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must end after its start"),
			"time_range",
		)
	}
	p := t.copying.Load()
	if p == nil {
		return nil, driver.Failure{
			Message: "Cannot read samples back",
			Description: "The task does not copy now. Start it, wait until it " +
				"reaches the other Core, and try again.",
		}
	}
	p.askBack(*args.TimeRange)
	p.save(ctx)
	return nil, nil
}

// bringBack brings back the samples that a person asks for, until the caller calls
// stop.
func (t *copyTask) bringBack(
	ctx context.Context,
	there *there,
	to target,
) (stop func()) {
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(t.factoryCfg.Instrumentation),
	)
	sCtx.Go(func(ctx context.Context) error {
		brk, err := breaker.NewBreaker(
			engine.DefaultConfig.Retry.Override(t.factoryCfg.Retry),
		)
		if err != nil {
			return err
		}
		for ctx.Err() == nil {
			askCtx, cancel := context.WithCancel(ctx)
			if tr := to.progress.backAsked(cancel); tr != nil {
				brk.Reset()
				t.readBack(askCtx, there, to, *tr, &brk)
			}
			<-askCtx.Done()
			cancel()
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	return func() {
		cancel()
		if err := sCtx.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			t.factoryCfg.L.Error("failed to read samples back", zap.Error(err))
		}
	}
}

// readBack brings back the samples in tr. It tries again after an error, with the waits
// of brk, until ctx ends.
func (t *copyTask) readBack(
	ctx context.Context,
	there *there,
	to target,
	tr telem.TimeRange,
	brk *breaker.Breaker,
) {
	for {
		refused, reduced, err := t.tryReadBack(ctx, there, to, tr)
		if err == nil {
			text := "The samples of this copy are back."
			if reduced > 0 {
				text += fmt.Sprintf(
					" This leaves out %s whose copy holds, or once held, averages, "+
						"minimums, or maximums.", count(reduced, "channel"),
				)
			}
			if n := len(refused.Channels); n > 0 {
				text = fmt.Sprintf(
					"Samples of %s are not back, since this Core refused them: %s. "+
						"Read them back again once no writer holds their time.",
					count(n, "channel"), t.nameErr(ctx, refused.Err),
				)
			}
			to.progress.endBack(ctx, text)
			return
		}
		text := "The samples to read back wait for the link."
		if !link.IsDisconnected(err) {
			text = fmt.Sprintf(
				"Failed to read samples back: %s. It tries again.", t.nameErr(ctx, err),
			)
		}
		to.progress.sayBack(ctx, text)
		if !brk.Wait(ctx) {
			return
		}
	}
}

// nameErr returns the text of err, which names each channel in it.
func (t *copyTask) nameErr(ctx context.Context, err error) string {
	return t.factoryCfg.Channel.NameErrors(ctx, err, nil).Error()
}

// takeUnits gives each channel of keys the entries of its units with those keys that
// its copy in held has and that it lacks.
func (t *copyTask) takeUnits(
	ctx context.Context,
	held map[channel.Key]thereChannel,
	keys map[channel.Key][]channel.UnitKey,
) error {
	units := lo.MapValues(keys, func(
		keys []channel.UnitKey, ch channel.Key,
	) map[channel.UnitKey]string {
		return lo.PickByKeys(held[ch].Units, keys)
	})
	return t.factoryCfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return t.factoryCfg.Channel.NewWriter(tx).RestoreUnits(ctx, units)
	})
}

// tryReadBack brings back the samples in tr, until an error. reduced is how many copies
// it leaves out, since they hold other values than samples.
func (t *copyTask) tryReadBack(
	ctx context.Context,
	there *there,
	to target,
	tr telem.TimeRange,
) (refused readback.Refused, reduced int, err error) {
	held, err := to.held(ctx, there)
	if err != nil {
		return readback.Refused{}, 0, err
	}
	copies := make(map[channel.Key]readback.Copy, len(to.here))
	for _, c := range to.here {
		switch there, ok := held[c.Key()]; {
		case !ok:
		case there.Reduced:
			reduced++
		default:
			copies[c.Key()] = readback.Copy{
				Key: there.Key, DataType: there.DataType, Unit: uint16(c.Unit),
			}
		}
	}
	refused, err = readback.Run(ctx, readback.Config{
		Remote: there,
		CheckRemote: func(ctx context.Context) error {
			return to.check(ctx, there)
		},
		Framer:  t.factoryCfg.Framer,
		Channel: t.factoryCfg.Channel,
		Copies:  copies,
		TakeUnits: func(
			ctx context.Context, keys map[channel.Key][]channel.UnitKey,
		) error {
			return t.takeUnits(ctx, held, keys)
		},
		Deletes:   to.progress.backDeletes(),
		Name:      t.task.Name,
		TimeRange: tr,
		OnState: func(s readback.State) {
			text := fmt.Sprintf(
				"Samples come back from the other Core, newest first: %d%% done.",
				int(s.Done*100),
			)
			if s.NoRoom {
				text = "The samples to read back wait for free disk space on this Core."
			}
			to.progress.sayBack(ctx, text)
		},
	})
	return refused, reduced, err
}
