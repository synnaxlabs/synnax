// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine

import (
	"context"
	"io"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// errDeleting ends a part of the late spans early when a delete waits.
var errDeleting = errors.New("a delete waits for the part to end")

// lateWriter writes what the copies lack from before their newest samples.
type lateWriter struct {
	*writer.Writer
	// every is the time between two commits.
	every     time.Duration
	committed time.Time
}

// Write writes fr, takes the answers so far, and commits once a commit is due.
func (w *lateWriter) Write(ctx context.Context, fr framer.Frame) error {
	if err := w.Writer.Write(ctx, fr); err != nil {
		return err
	}
	if err := w.TakeAnswers(); err != nil {
		return err
	}
	if time.Since(w.committed) < w.every {
		return nil
	}
	w.committed = time.Now()
	return w.Commit()
}

// writeLate calls write with a writer for the time tr of keys, which copies holds the
// copies of, and closes the writer after it. What write gives it of a channel must be
// in time order. It returns false when the other Core did not store all, or when write
// returned errDeleting. The late spans must then stay as they are.
func (e *Engine) writeLate(
	ctx context.Context,
	copies map[channel.Key]writer.Copy,
	keys channel.Keys,
	tr telem.TimeRange,
	onStore func([]late.Fill),
	write func(*lateWriter) error,
) (whole bool, err error) {
	groups, err := e.cfg.Framer.ClockGroups(ctx, keys, tr)
	if err != nil {
		return false, err
	}
	cfg := e.writerConfig(framer.WriterModePersistOnly, copies, groups)
	// The writer leaves out nothing that comes in time order. The time before a sample
	// that does not follow the last one holds no samples.
	cfg.OnSkip = func([]late.Fill) {}
	cfg.OnHold = func(channel.Keys, writer.Hold) {}
	cfg.OnStore = onStore
	cfg.OnRefuse = func(res writer.Response, _ []late.Fill) {
		whole = false
		// The spans stay as they are, so there is nothing to add.
		e.onRefuse(res, nil)
	}
	w, err := writer.Open(ctx, cfg, lo.SliceToMap(
		keys,
		func(key channel.Key) (channel.Key, telem.TimeStamp) { return key, tr.Start },
	))
	if err != nil {
		return false, err
	}
	whole = true
	defer func() {
		if errors.Is(err, errDeleting) {
			whole, err = false, nil
		}
		err = errors.Combine(errors.Skip(err, io.EOF), w.Close())
		if errors.Is(err, storage.ErrDiskFull) {
			// The live samples still stream there, so the attempt goes on.
			e.onRefuse(writer.Response{Unsaved: true}, nil)
			whole, err = false, nil
		}
	}()
	err = write(&lateWriter{
		Writer: w, every: e.cfg.CommitInterval.Duration(), committed: time.Now(),
	})
	return whole, err
}
