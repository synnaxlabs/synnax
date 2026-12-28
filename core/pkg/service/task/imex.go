// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

var _ imex.Exporter = (*Service)(nil)

// Type implements imex.Exporter.
func (s *Service) Type() resource.Type { return resource.TypeTask }

// Export retrieves the task identified by id from snap and serializes it as an
// imex.Envelope. The task's type-specific config is merged flat into the envelope body
// — the Driver reads a task file directly as its config, so the config is not nested
// under a `config` field; version, the fine-grained task type (e.g. "opc_read"), and
// name are stamped on top. The version is the config type's own number line, taken from
// its config store. Routing to this exporter still happens under the coarse "task"
// resource type via Type. It returns query.ErrNotFound if no task exists for id.Key,
// and a validation error if the task's type has no file form.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var t Task
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&t).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	if slices.Contains(s.cfg.ImExExcluded, t.Type) {
		return imex.Envelope{}, errors.Wrapf(
			validate.ErrValidation, "tasks of type %q have no file form", t.Type,
		)
	}
	store, ok := s.cfg.Configs.Store(t.Type)
	if !ok {
		return imex.Envelope{}, errors.Newf(
			"no config store registered for task type %q", t.Type,
		)
	}
	env := imex.Envelope{Version: store.Format().Version, Type: t.Type, Name: t.Name}
	err = store.Export(ctx, snap, t.Key, &env)
	if errors.Is(err, query.ErrNotFound) {
		err = env.Encode(map[string]any{})
	}
	if err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}

var _ imex.Importer = (*Service)(nil)

// retiredTypes are task types released builds created that no longer exist. An import
// of one fails with a retirement message instead of "unknown task type".
var retiredTypes = set.New("sequence", "heartbeat", "opcScanner", "Rack State")

// Match always reports false: task files always carry a type header, so a typeless
// body is never a task.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports true: a task needs each channel of its config. A channel that
// holds 0 stays as an empty slot, which the task status reports when the task
// configures.
func (*Service) RequiresLinks() bool { return true }

// Format implements imex.Importer. It returns only the resource type for a task type
// that has no config store, which Decode refuses.
func (s *Service) Format(typ string) imex.Format {
	if store, ok := s.cfg.Configs.Store(typ); ok {
		return store.Format()
	}
	return imex.Format{Type: resource.TypeTask}
}

// Decode decodes env as a task file — the flat body is the task's config with the type,
// name, and version headers stamped on top — that its Write creates as a draft on the
// rack of the devices that its config uses, or on no rack when it uses none. The
// version dispatches through the type's config store: legacy versions upgrade through
// the same rewrites as the boot migration, and a version newer than the store's returns
// a validation error. A file with no version header is a legacy Console export at
// version zero. With opts.Record, the Write replaces only the config of that task.
//
// The Write creates the task in the project of a tree file (project.SharedOwner), and
// as a global task from any other file. It takes no group from its options, because a
// task has none. It warns the user of each channel that a tree file leaves out and that
// the task cannot take from its device.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	store, ok := s.cfg.Configs.Store(env.Type)
	if !ok {
		if retiredTypes.Contains(env.Type) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"task type %q was removed and can no longer be imported", env.Type,
			)
		}
		return nil, errors.Wrapf(
			validate.ErrValidation, "unknown task type %q", env.Type,
		)
	}
	body, err := env.Decode[map[string]any]()
	if err != nil {
		return nil, err
	}
	delete(body, "version")
	delete(body, "type")
	delete(body, "name")
	decoded, err := store.Decode(
		ctx,
		env.Version,
		msgpack.EncodedJSON(body),
		env.DecodeOptions()...,
	)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		config, unwired, err := decoded.Import(ctx, tx, env.Name, opts)
		if err != nil {
			return resource.ID{}, err
		}
		if len(unwired) > 0 {
			if err = report.Write(
				ctx,
				tx,
				opts,
				s.cfg.Status,
				s.cfg.Instrumentation,
				unwiredWarning(env.Name, unwired),
			); err != nil {
				return resource.ID{}, err
			}
		}
		if opts.Record != nil {
			key, err := resource.ParseUUIDKey(*opts.Record)
			if err != nil {
				return resource.ID{}, err
			}
			if _, err = s.NewWriter(tx).Apply(ctx, key, NewSetAction(SetPayload{
				Path: []string{"config"}, Value: config,
			})); err != nil {
				return resource.ID{}, fileError(err)
			}
			return *opts.Record, nil
		}
		owner, err := project.SharedOwner(opts.Parent, opts.Tree)
		if err != nil {
			return resource.ID{}, err
		}
		t := Task{Name: env.Name, Type: env.Type, Config: config, Project: owner}
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if err := w.Create(ctx, &t); err != nil {
			return resource.ID{}, fileError(err)
		}
		return ResourceID(t.Key), nil
	}, nil
}

// fileError roots each path error of a task created from a file at the file, which
// holds the fields of the config at its root. It returns any other error as it is.
func fileError(err error) error {
	if members := errors.UnwrapMulti(err); members != nil {
		rooted := make([]error, len(members))
		for i, member := range members {
			rooted[i] = fileError(member)
		}
		return errors.Join(rooted...)
	}
	pathErr, ok := errors.AsType[validate.PathError](err)
	if !ok || len(pathErr.Path) < 2 || pathErr.Path[0] != "config" {
		return err
	}
	pathErr.Path = pathErr.Path[1:]
	return pathErr
}

// unwiredWarning returns the warning for the task named name, whose file leaves out the
// channel of each of slots, which the task cannot take from its device.
func unwiredWarning(name string, slots []wiring.Slot) status.Status[any] {
	places := make([]string, len(slots))
	for i, s := range slots {
		places[i] = s.Place
	}
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Imported a task without some of its channels",
		Description: fmt.Sprintf(
			"The file leaves the channels of these places to the device, but the task "+
				"has no device, or the device does not hold exactly one channel for "+
				"them: %s. Pick a channel for each one in the task.",
			strings.Join(places, ", "),
		),
	}
}
