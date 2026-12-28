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
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
	replaced := make(map[v4.Key][]string)
	if err := config.RewriteStored(ctx, tx, func(c E) bool {
		outs := outputs(c)
		last := make(map[channel.Key]int, len(outs))
		for i, o := range outs {
			if !o.Disabled && o.Command != 0 {
				last[o.Command] = i
			}
		}
		key := c.GorpKey()
		for i, o := range outs {
			if j, ok := last[o.Command]; ok && !o.Disabled && i != j {
				disable(c, i)
				replaced[key] = append(replaced[key], o.Name)
			}
		}
		return len(replaced[key]) > 0
	}); err != nil {
		return err
	}
	for key, names := range replaced {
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
