// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"context"
	"reflect"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// Background is a source of a background warning. A source earlier in this order shows
// over a later one.
type Background uint8

const (
	// BackgroundBlockedWrites is for writes that the controller of a channel blocks.
	BackgroundBlockedWrites Background = iota
	// BackgroundGaps is for samples that the task did not save.
	BackgroundGaps
	// BackgroundScaling is for a channel that does not hold its scaled values exactly.
	BackgroundScaling
	backgroundSources
)

// StatusHandler is the authority on a live task instance's status. It retains the
// last status the instance sent so a command that needs no work can be answered by
// re-sending it, without reading the server. Safe for concurrent use.
type StatusHandler struct {
	db  *gorp.DB
	svc *status.Service
	// mu guards stat, prior, and background. Every write holds it, so writes land in
	// the order of the transitions they carry. A write must not call back into the
	// handler.
	mu sync.Mutex
	// stat is the last status sent, seeded at construction before any send.
	stat task.Status
	// prior is the status text and data that the active warning replaced.
	prior struct {
		variant     status.Variant
		message     string
		description string
		data        msgpack.EncodedJSON
	}
	// background holds the warning of each source, indexed by Background.
	background [backgroundSources]Warning
	// replied is true while the stored status is a Reply. The next report of a problem
	// then shows it again, even when it has the text of the last one.
	replied bool
}

// NewStatusHandler seeds a handler for a fresh instance of t: success variant, not
// running, "Task configured" message.
func NewStatusHandler(db *gorp.DB, svc *status.Service, t task.Task) *StatusHandler {
	return &StatusHandler{db: db, svc: svc, stat: task.Status{
		Owner:   new(t.ResourceID()),
		Name:    t.Name,
		Variant: status.VariantSuccess,
		Message: "Task configured",
		Details: task.NewStatusDetails(t, false),
	}}
}

// Send records a status transition and writes it, answering cmdKey (NoCommand for
// unsolicited updates). It replaces the prior description, so an empty one clears it,
// and clears the data of a prior warning. A status that does not run clears the
// background warnings.
func (h *StatusHandler) Send(
	ctx context.Context,
	cmdKey string,
	variant status.Variant,
	running bool,
	message string,
	description string,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stat.Variant = variant
	h.stat.Message = message
	h.stat.Description = description
	h.stat.Details.Data = nil
	h.stat.Details.Running = running
	h.stat.Details.Cmd = cmdKey
	if !running {
		h.background = [backgroundSources]Warning{}
	}
	return h.write(ctx, h.stamp())
}

// SetBackground sets the background warning of source to w. The first source in
// Background order with a warning shows while the instance runs with no warning or
// error of its own. An empty w clears the warning of source. A warning or error of the
// instance hides it, and clearing that warning does not clear it. It does nothing while
// the instance does not run, or when w has the text of the current one, unless a Reply
// hides that one. A failed write leaves the current one, so the next call writes w
// again.
func (h *StatusHandler) SetBackground(
	ctx context.Context,
	source Background,
	w Warning,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.background[source]
	if !h.stat.Details.Running || !h.isHidden(w) && prev.sameText(w) {
		return nil
	}
	shown := h.shownBackground()
	h.background[source] = w
	if !h.isHidden(shown) && h.shownBackground().sameText(shown) {
		return nil
	}
	stat := h.stamp()
	stat.Details.Cmd = NoCommand
	if err := h.write(ctx, stat); err != nil {
		h.background[source] = prev
		return err
	}
	return nil
}

// shownBackground returns the warning of the first source that has one, or an empty
// one. Requires mu.
func (h *StatusHandler) shownBackground() Warning {
	for _, w := range h.background {
		if w.Message != "" {
			return w
		}
	}
	return Warning{}
}

// Warn records an unsolicited warning, leaving the running state as it was. A warning
// with the message and description of the active one writes nothing, so a retry loop
// can call Warn on every attempt. A failed write leaves the active status as it was, so
// the next call writes the warning again.
func (h *StatusHandler) Warn(ctx context.Context, w Warning) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	active := h.stat.Variant == status.VariantWarning
	if active && !h.isHidden(w) &&
		h.stat.Message == w.Message && h.stat.Description == w.Description {
		return nil
	}
	next := h.stat
	next.Variant = status.VariantWarning
	next.Message = w.Message
	next.Description = w.Description
	next.Details.Data = w.Data
	next.Details.Cmd = NoCommand
	next.Time = telem.Now()
	if err := h.write(ctx, next); err != nil {
		return err
	}
	if !active {
		h.keepPrior()
	}
	h.stat = next
	return nil
}

// isHidden reports whether a Reply hides w. Requires mu.
func (h *StatusHandler) isHidden(w Warning) bool {
	return h.replied && w.Message != ""
}

// keepPrior keeps the active status for clearWarning to restore. Requires mu.
func (h *StatusHandler) keepPrior() {
	h.prior.variant = h.stat.Variant
	h.prior.message = h.stat.Message
	h.prior.description = h.stat.Description
	h.prior.data = h.stat.Details.Data
}

// clearWarning restores the status that the active warning replaced. It writes
// nothing when no warning is active. A failed write leaves the warning active, so the
// next call clears it again.
func (h *StatusHandler) clearWarning(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stat.Variant != status.VariantWarning {
		return nil
	}
	next := h.stat
	next.Variant = h.prior.variant
	next.Message = h.prior.message
	next.Description = h.prior.description
	next.Details.Data = h.prior.data
	next.Details.Cmd = NoCommand
	next.Time = telem.Now()
	if err := h.write(ctx, next); err != nil {
		return err
	}
	h.stat = next
	return nil
}

// SendRunning writes an unsolicited status with the text and data of an instance that
// runs with no error. It writes nothing when the instance does not run or reports an
// error. An active warning keeps its variant and text and takes only the data; the text
// shows when the warning clears. A failed write leaves the status as it was.
func (h *StatusHandler) SendRunning(
	ctx context.Context,
	message string,
	description string,
	data msgpack.EncodedJSON,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.stat.Details.Running || h.stat.Variant == status.VariantError {
		return nil
	}
	warning := h.stat.Variant == status.VariantWarning
	next := h.stat
	if !warning {
		next.Message = message
		next.Description = description
	}
	next.Details.Data = data
	next.Details.Cmd = NoCommand
	next.Time = telem.Now()
	if err := h.write(ctx, next); err != nil {
		return err
	}
	if warning {
		h.prior.variant = status.VariantSuccess
		h.prior.message = message
		h.prior.description = description
		h.prior.data = data
	}
	h.stat = next
	return nil
}

// sendState writes an unsolicited status of an instance that runs, over any warning or
// error before it, so a run can leave an error that it recovered from. It writes
// nothing when the instance does not run, or when the active status has the same
// variant, text, and data, so a retry loop can call it on every attempt. A failed write
// leaves the status as it was.
func (h *StatusHandler) sendState(
	ctx context.Context,
	variant status.Variant,
	message string,
	description string,
	data msgpack.EncodedJSON,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	hidden := h.replied && variant != status.VariantSuccess
	if !h.stat.Details.Running || !hidden && h.stat.Variant == variant &&
		h.stat.Message == message && h.stat.Description == description &&
		reflect.DeepEqual(h.stat.Details.Data, data) {
		return nil
	}
	next := h.stat
	next.Variant = variant
	next.Message = message
	next.Description = description
	next.Details.Data = data
	next.Details.Cmd = NoCommand
	next.Time = telem.Now()
	if err := h.write(ctx, next); err != nil {
		return err
	}
	if variant == status.VariantWarning && h.stat.Variant != variant {
		h.keepPrior()
	}
	h.stat = next
	return nil
}

// Ack answers cmdKey by re-sending the current status, re-asserting the running
// state, for a command that needs no work.
func (h *StatusHandler) Ack(ctx context.Context, cmdKey string, running bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stat.Details.Running = running
	h.stat.Details.Cmd = cmdKey
	return h.write(ctx, h.stamp())
}

// Reply answers cmdKey with the result of a command that leaves the task state as it
// was, such as a connection test. The handler does not retain the reply, so later
// statuses carry neither its message nor its data.
func (h *StatusHandler) Reply(
	ctx context.Context,
	cmdKey string,
	variant status.Variant,
	message string,
	description string,
	data msgpack.EncodedJSON,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	stat := h.stamp()
	stat.Variant = variant
	stat.Message = message
	stat.Description = description
	stat.Details.Cmd = cmdKey
	stat.Details.Data = data
	if err := h.store(ctx, stat); err != nil {
		return err
	}
	h.replied = true
	return nil
}

// stamp refreshes the status time and returns a copy.
func (h *StatusHandler) stamp() task.Status {
	h.stat.Time = telem.Now()
	return h.stat
}

// write stores stat with the background warning over it, when stat runs with no
// warning or error. Requires mu.
func (h *StatusHandler) write(ctx context.Context, stat task.Status) error {
	if w := h.shownBackground(); w.Message != "" &&
		stat.Details.Running &&
		stat.Variant == status.VariantSuccess {
		stat.Variant = status.VariantWarning
		stat.Message = w.Message
		stat.Description = w.Description
	}
	if err := h.store(ctx, stat); err != nil {
		return err
	}
	h.replied = false
	return nil
}

// store keeps the stored status name, since a rename updates it while the instance
// runs.
func (h *StatusHandler) store(ctx context.Context, stat task.Status) error {
	return h.db.WithTx(ctx, func(tx gorp.Tx) error {
		var prev task.Status
		if err := h.svc.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](*stat.Owner)).
			Entry(&prev).
			Exec(ctx, tx); err == nil {
			stat.Name = prev.Name
		} else if !errors.Is(err, query.ErrNotFound) {
			return err
		}
		return h.svc.NewWriter(tx).Set(ctx, &stat)
	})
}

// ConfigReporter reports the errors of tasks that fail to configure. A factory builds
// one and uses it for every task it configures.
type ConfigReporter struct {
	// DB opens the transactions that status writes run in.
	DB *gorp.DB
	// Status writes the error statuses.
	Status *status.Service
	alamos.Instrumentation
}

// Report reports err for t, which failed to configure, with an error status that
// answers cmdKey, or NoCommand at boot. When the stored status shows the task running
// on its rack, the Driver keeps the instance of its last deploy, so the status keeps
// the running state and the config hash of that deploy. Otherwise no instance runs, so
// the status carries no config hash.
func (r ConfigReporter) Report(
	ctx context.Context,
	t task.Task,
	cmdKey string,
	err error,
) {
	if sErr := r.DB.WithTx(ctx, func(tx gorp.Tx) error {
		stat := task.Status{
			Owner:       new(t.ResourceID()),
			Name:        t.Name,
			Variant:     status.VariantError,
			Message:     "Failed to configure task",
			Description: describe(err),
			Details:     task.StatusDetails{Rack: t.Rack},
		}
		var prev task.Status
		rErr := r.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](*stat.Owner)).
			Entry(&prev).
			Exec(ctx, tx)
		if rErr != nil && !errors.Is(rErr, query.ErrNotFound) {
			return rErr
		}
		if rErr == nil {
			stat.Name = prev.Name
			if prev.Details.Running && prev.Details.Rack != nil && t.Rack != nil &&
				*prev.Details.Rack == *t.Rack {
				stat.Details = prev.Details
				stat.Message = "Failed to deploy changes"
				stat.Description = "The task still runs its last deployed config. " +
					stat.Description
			}
		}
		stat.Details.Cmd = cmdKey
		stat.Details.Data = nil
		stat.Time = telem.Now()
		return r.Status.NewWriter(tx).Set(ctx, &stat)
	}); sErr != nil {
		r.L.Error(
			"failed to set configuration status",
			zap.Stringer("task", t),
			zap.Error(sErr),
		)
	}
}

// describe returns the description of a configure error. A Failure says what to do in
// its own description, such as to edit the settings of a device. Any other error reads
// as task.Describe words it.
func describe(err error) string {
	if f, ok := errors.AsType[Failure](err); ok {
		return f.Description
	}
	return task.Describe(err)
}
