// Copyright 2027 Synnax Labs, Inc.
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
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/readback"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// bringBack brings back the samples that a person asks for, until the caller calls
// stop.
func (w *worker) bringBack(
	ctx context.Context,
	there *there,
	to target,
) (stop func()) {
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(w.cfg.Instrumentation),
	)
	sCtx.Go(func(ctx context.Context) error {
		brk, err := breaker.NewBreaker(
			engine.DefaultConfig.Retry.Override(w.cfg.Retry),
		)
		if err != nil {
			return err
		}
		for ctx.Err() == nil {
			askCtx, cancel := context.WithCancel(ctx)
			if ask := to.progress.backAsked(w.link, cancel); ask != nil {
				brk.Reset()
				w.readBack(askCtx, there, to, *ask, &brk)
				w.look()
			}
			<-askCtx.Done()
			cancel()
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	return func() {
		cancel()
		if err := sCtx.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			w.cfg.L.Error("failed to read samples back", zap.Error(err))
		}
	}
}

// readBack brings back the samples of ask. It tries again after an error, with the
// waits of brk, until ctx ends.
func (w *worker) readBack(
	ctx context.Context,
	there *there,
	to target,
	ask ReadBack,
	brk *breaker.Breaker,
) {
	for {
		woken := w.waker.woken()
		refused, left, err := w.tryReadBack(ctx, there, to, ask)
		if err == nil {
			to.progress.endBack(ctx, w.backResult(ctx, refused, left))
			return
		}
		to.progress.sayBack(ctx, w.failedBack(ctx, err))
		if !brk.WaitOr(ctx, woken) {
			return
		}
	}
}

// failedBack says why a read-back that ended with err waits. It tries again in each
// case, but a refused user needs a person first.
func (w *worker) failedBack(ctx context.Context, err error) backState {
	if link.IsDisconnected(err) {
		return backState{text: "The samples to read back wait for the link."}
	}
	if errors.Is(err, access.ErrDenied) {
		return backState{misses: true, text: "The user of the link cannot read the " +
			"samples back. They come back once that user has access there. " +
			errorText(w.cfg.Channel.NameErrors(ctx, err, nil))}
	}
	return backState{misses: true, retries: true, text: fmt.Sprintf(
		"Failed to read samples back: %s. It tries again.", w.nameErr(ctx, err),
	)}
}

// backResult says how a read-back went that is over. left holds the origins of the
// copies that it left out, which did not always get every sample.
func (w *worker) backResult(
	ctx context.Context,
	refused readback.Refused,
	left []channel.Origin,
) backState {
	n := len(refused.Channels)
	back := backState{
		text: "The samples of this copy are back.", misses: n > 0 || len(left) > 0,
	}
	if n > 0 {
		back.text = fmt.Sprintf(
			"Samples of %s are not back, since this Core refused them: %s. Read them "+
				"back again once no writer holds their time.",
			count(n, "channel"), w.nameErr(ctx, refused.Err),
		)
	}
	if len(left) > 0 {
		back.text += leftOut(left)
	}
	return back
}

// nameErr returns the text of err, which names each channel in it.
func (w *worker) nameErr(ctx context.Context, err error) string {
	return w.cfg.Channel.NameErrors(ctx, err, nil).Error()
}

// takeUnits gives each channel of keys the entries of its units with those keys that
// its copy in held has and that it lacks.
func (w *worker) takeUnits(
	ctx context.Context,
	held map[channel.Key]thereChannel,
	keys map[channel.Key][]channel.UnitKey,
) error {
	units := lo.MapValues(keys, func(
		keys []channel.UnitKey, ch channel.Key,
	) map[channel.UnitKey]string {
		return lo.PickByKeys(held[ch].Units, keys)
	})
	return w.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return w.cfg.Channel.NewWriter(tx).RestoreUnits(ctx, units)
	})
}

// tryReadBack brings back the samples of ask, until an error. left holds the origins of
// the copies that it leaves out, which did not always get every sample.
func (w *worker) tryReadBack(
	ctx context.Context,
	there *there,
	to target,
	ask ReadBack,
) (refused readback.Refused, left []channel.Origin, err error) {
	held, err := to.held(ctx, there)
	if err != nil {
		return readback.Refused{}, nil, err
	}
	// A copy is read back also when no policy covers its channel any more.
	var here []channel.Channel
	if err = w.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(lo.Keys(held)...)).
		SkipMissingKeys().
		Entries(&here).
		Exec(ctx, w.cfg.DB); err != nil {
		return readback.Refused{}, nil, err
	}
	copies := make(map[channel.Key]readback.Copy, len(here))
	for _, c := range here {
		there := held[c.Key()]
		if !ask.Incomplete && !isWhole(*there.Origin) {
			left = append(left, *there.Origin)
			continue
		}
		copies[c.Key()] = readback.Copy{
			Key: there.Key, DataType: there.DataType, Unit: uint16(c.Unit),
		}
	}
	refused, err = readback.Run(ctx, readback.Config{
		Remote: there,
		CheckRemote: func(ctx context.Context) error {
			return to.check(ctx, there)
		},
		Framer:  w.cfg.Framer,
		Channel: w.cfg.Channel,
		Copies:  copies,
		TakeUnits: func(
			ctx context.Context, keys map[channel.Key][]channel.UnitKey,
		) error {
			return w.takeUnits(ctx, held, keys)
		},
		Deletes:   to.progress.backDeletes(to.destination),
		Name:      engineName,
		TimeRange: ask.TimeRange,
		OnState: func(s readback.State) {
			back := backState{text: fmt.Sprintf(
				"Samples come back from the other Core, newest first: %d%% done.",
				int(s.Done*100),
			)}
			if s.NoRoom {
				back = backState{misses: true, text: "The samples to read back wait " +
					"for free disk space on this Core."}
			}
			to.progress.sayBack(ctx, back)
		},
	})
	return refused, left, err
}

// leftOut says that a read-back left out the copies with origins, which did not
// always get every sample.
func leftOut(origins []channel.Origin) string {
	holds := "did not always get every sample"
	if lo.EveryBy(origins, func(o channel.Origin) bool { return o.Rate != nil }) {
		rate := lo.Max(lo.Map(origins, func(o channel.Origin, _ int) telem.Rate {
			return *o.Rate
		}))
		holds = "once got at most " + strconv.FormatFloat(
			float64(rate),
			'g',
			6,
			64,
		) + " Hz"
	}
	return fmt.Sprintf(
		" The read-back leaves out %s whose copy %s. If another Core has every sample, "+
			"bring them back from there first. Then bring these back too.",
		count(len(origins), "channel"),
		holds,
	)
}
