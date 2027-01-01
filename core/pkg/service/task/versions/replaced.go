// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"context"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"go.uber.org/zap"
)

// Output is an output of a stored write task.
type Output struct {
	// Name names the output in the log, such as its port.
	Name string
	// Command is the command channel of the output, or zero when it has none.
	Command channel.Key
	// Disabled is whether the task skips the output.
	Disabled bool
}

// replaced returns the position of each enabled output of outputs that has the command
// channel of a later enabled output.
func replaced(outputs []Output) []int {
	last := make(map[channel.Key]int, len(outputs))
	for i, o := range outputs {
		if !o.Disabled && o.Command != 0 {
			last[o.Command] = i
		}
	}
	var positions []int
	for i, o := range outputs {
		if j, ok := last[o.Command]; ok && !o.Disabled && i != j {
			positions = append(positions, i)
		}
	}
	return positions
}

// DisableReplaced switches off each enabled output of the stored configs of type C that
// has the command channel of a later enabled output, and logs it with the name of its
// task. A 0.62 Driver drove only the last output of a command and started the task,
// while a newer Driver refuses such a task. The outputs callback returns the outputs of
// a config, and disable switches off the one at position i. Call it from a migration
// that runs on the tables of a 0.62 store.
func DisableReplaced[C any, E interface {
	*C
	gorp.Entry[uuid.UUID]
}](
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	outputs func(E) []Output,
	disable func(c E, i int),
) error {
	disabled := make(map[v4.Key][]string)
	if err := config.RewriteStored(ctx, tx, func(c E) bool {
		names := disableAll(c, outputs, disable)
		if len(names) == 0 {
			return false
		}
		disabled[c.GorpKey()] = names
		return true
	}); err != nil {
		return err
	}
	for key, names := range disabled {
		var tasks []v4.Task
		if err := gorp.BindValues(gorp.NewRetrieve[v4.Key, *v4.Task]().
			Where(gorp.MatchKeys[v4.Key, *v4.Task](key)).
			SkipMissingKeys(), &tasks).Exec(ctx, tx); err != nil {
			return err
		}
		name := key.String()
		if len(tasks) > 0 {
			name = tasks[0].Name
		}
		ins.L.Warn(
			"switched off the outputs of a task that a later output replaced",
			zap.String("task", name),
			zap.Strings("outputs", names),
		)
	}
	return nil
}

// disableAll switches off each output of c that replaced returns, and returns their
// names.
func disableAll[E any](
	c E,
	outputs func(E) []Output,
	disable func(c E, i int),
) []string {
	outs := outputs(c)
	off := replaced(outs)
	names := make([]string, 0, len(off))
	for _, i := range off {
		disable(c, i)
		names = append(names, outs[i].Name)
	}
	return names
}

// ImportReplaced returns the ImportEntry of the config service of a write task. It
// changes a file of an older version as DisableReplaced changes a stored config, and
// tells the person which outputs it switched off. A file of the latest version keeps
// its outputs, so its deploy fails as that of any new config does.
func ImportReplaced[E any](
	statuses *status.Service,
	ins alamos.Instrumentation,
	outputs func(E) []Output,
	disable func(c E, i int),
) func(context.Context, gorp.Tx, string, imex.ImportOptions, bool, E) error {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		name string,
		opts imex.ImportOptions,
		older bool,
		c E,
	) error {
		if !older {
			return nil
		}
		names := disableAll(c, outputs, disable)
		if len(names) == 0 {
			return nil
		}
		return report.Write(ctx, tx, opts, statuses, ins, status.Status[any]{
			Name:    name,
			Variant: status.VariantWarning,
			Message: "Imported a task with some outputs disabled",
			Description: "Two outputs of a task can no longer have the same command " +
				"channel. In the file, a later output has the command channel of each " +
				"of these, so they are disabled: " + strings.Join(names, ", ") +
				". To use one, give it its own command channel.",
		})
	}
}
