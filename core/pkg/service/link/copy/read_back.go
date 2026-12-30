// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy

import (
	"context"
	"fmt"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/readback"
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
	if tr := args.TimeRange; tr != nil && tr.Start >= tr.End {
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
	p.askBack(args.TimeRange)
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
		for ctx.Err() == nil {
			askCtx, cancel := context.WithCancel(ctx)
			if tr := to.progress.backAsked(cancel); tr == nil {
				<-askCtx.Done()
			} else if err := t.readBack(askCtx, there, to, *tr); err != nil {
				cancel()
				return err
			}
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

// readBack brings back the samples in tr. It tries again after an error, until ctx
// ends.
func (t *copyTask) readBack(
	ctx context.Context,
	there *there,
	to target,
	tr telem.TimeRange,
) error {
	brk, err := breaker.NewBreaker(
		engine.DefaultConfig.Retry.Override(t.factoryCfg.Retry),
	)
	if err != nil {
		return err
	}
	for {
		refused, err := t.tryReadBack(ctx, there, to, tr)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			text := "Every sample that the other Core holds is back."
			if n := len(refused.Channels); n > 0 {
				text = fmt.Sprintf(
					"Samples of %s are not back, since a writer here holds their "+
						"time: %s. Close the writer, and read them back again.",
					count(n, "channel"), refused.Err,
				)
			}
			to.progress.endBack(ctx, text)
			return nil
		}
		text := "The samples to read back wait for the link."
		if !link.IsDisconnected(err) {
			text = fmt.Sprintf("Failed to read samples back: %s. It tries again.", err)
		}
		to.progress.sayBack(ctx, text)
		if !brk.Wait(ctx) {
			return nil
		}
	}
}

// tryReadBack brings back the samples in tr, until an error.
func (t *copyTask) tryReadBack(
	ctx context.Context,
	there *there,
	to target,
	tr telem.TimeRange,
) (readback.Refused, error) {
	held, err := there.copies(ctx)
	if err != nil {
		return readback.Refused{}, err
	}
	copies := make(map[channel.Key]readback.Copy, len(to.here))
	for _, c := range to.here {
		if there, ok := held[c.Key()]; ok {
			copies[c.Key()] = readback.Copy{Key: there.Key, DataType: there.DataType}
		}
	}
	return readback.Run(ctx, readback.Config{
		Remote:    there,
		Framer:    t.factoryCfg.Framer,
		Channel:   t.factoryCfg.Channel,
		Copies:    copies,
		Deletes:   to.progress.deletes,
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
}
