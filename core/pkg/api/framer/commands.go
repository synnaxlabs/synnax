// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"
	"encoding/json/v2"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/file"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/logix"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// probe is a scan task type whose commands can connect to a target, or send a request,
// that the command arguments give, not a stored record.
type probe struct {
	// target is the type of the stored records that the task connects to.
	target resource.Type
	// fromArgs returns whether cmd connects to a target, or sends a request, that its
	// arguments give.
	fromArgs func(cmd task.Command) bool
}

// probes maps each scan task type to its probe.
var probes = map[string]probe{
	ethercat.ScanTaskType: {
		target:   resource.TypeEtherCATMaster,
		fromArgs: isType("test_interface"),
	},
	http.ScanTaskType: {target: resource.TypeHTTPServer, fromArgs: httpFromArgs},
	kafka.ScanTaskType: {
		target:   resource.TypeKafkaCluster,
		fromArgs: isType("test_connection"),
	},
	logix.ScanTaskType: {
		target:   resource.TypeLogixController,
		fromArgs: isType("test_connection"),
	},
	modbus.ScanTaskType: {
		target:   resource.TypeModbusServer,
		fromArgs: isType("test_connection"),
	},
	opcua.ScanTaskType: {target: resource.TypeOPCUAServer, fromArgs: opcuaFromArgs},
}

// updateOnly maps each task type to its commands that need update access on the task.
// They change a device or the computer of the Driver, or read the files of that
// computer, so create access on a target does not cover them.
var updateOnly = map[string]set.Set[string]{
	ethercat.ScanTaskType: set.New("set_standalone", "disable_dewesoft_filter"),
	file.BrowserTaskType:  set.New("list"),
	opcua.ScanTaskType:    set.New("regenerate_certificate"),
}

// NeedsTaskUpdate returns whether only a subject with update access on a task of the
// given type may run cmd on it.
func NeedsTaskUpdate(taskType string, cmd task.Command) bool {
	return updateOnly[taskType].Contains(cmd.Type)
}

func isType(t string) func(task.Command) bool {
	return func(cmd task.Command) bool { return cmd.Type == t }
}

// hasGrant returns whether cmd carries a grant. The Driver runs the command of a grant
// in place of the command that carries it, so a command with a grant can connect to any
// server.
func hasGrant(cmd task.Command) bool {
	_, ok := cmd.Args["grant"]
	return ok
}

// httpFromArgs returns whether an HTTP scan command sends a request that its arguments
// give. A sample names a stored server, but its arguments give the method, path, and
// body.
func httpFromArgs(cmd task.Command) bool {
	return hasGrant(cmd) || cmd.Type == "test_connection" || cmd.Type == "sample"
}

// mayNeedAccess returns whether cmd needs an access check on a task of some type.
func mayNeedAccess(cmd task.Command) bool {
	for taskType := range updateOnly {
		if NeedsTaskUpdate(taskType, cmd) {
			return true
		}
	}
	for _, p := range probes {
		if p.fromArgs(cmd) {
			return true
		}
	}
	return false
}

// opcuaFromArgs returns whether an OPC UA scan command connects to the server in its
// arguments. A browse or a read uses the stored server named by "device" when it has
// one.
func opcuaFromArgs(cmd task.Command) bool {
	if hasGrant(cmd) {
		return true
	}
	switch cmd.Type {
	case "test_connection", "get_endpoints":
		return true
	case "browse", "browse_variables", "read_node":
		device, _ := cmd.Args["device"].(string)
		return device == ""
	}
	return false
}

// checkCommands returns an error wrapping access.ErrDenied when fr holds a command that
// the subject may not send. A command that NeedsTaskUpdate names needs update access on
// the task. A command that connects to a target or sends a request that its arguments
// give needs update access on the task or create access on the target type. Either
// command needs update access on the task when the task does not exist. A sample on the
// command channel that is not a command is a validation error.
func (s *Service) checkCommands(
	ctx context.Context,
	subject resource.ID,
	fr Frame,
) error {
	cmds, err := s.checkedCommands(fr)
	if err != nil || len(cmds) == 0 {
		return err
	}
	return s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var allowed map[access.Action]func(resource.ID) bool
		for _, cmd := range cmds {
			var t task.Task
			err := s.cfg.Task.NewRetrieve().
				Where(task.MatchKeys(cmd.Task)).
				Entry(&t).
				Exec(ctx, snap)
			if err != nil && !errors.Is(err, query.ErrNotFound) {
				return err
			}
			found := err == nil
			p, ok := probes[t.Type]
			probing := ok && p.fromArgs(cmd)
			strict := !found || NeedsTaskUpdate(t.Type, cmd)
			if !strict && !probing {
				continue
			}
			if allowed == nil {
				if allowed, err = s.allowedActions(ctx, snap, subject); err != nil {
					return err
				}
			}
			id := task.ResourceID(cmd.Task)
			if allowed[access.ActionUpdate](id) ||
				(!strict && allowed[access.ActionCreate](resource.ID{Type: p.target})) {
				continue
			}
			return access.Denied(subject, access.ActionUpdate, id)
		}
		return nil
	})
}

// checkedCommands returns the commands in fr that may need an access check. A sample on
// the command channel that is not a command is a validation error.
func (s *Service) checkedCommands(fr Frame) ([]task.Command, error) {
	var cmds []task.Command
	for key, sr := range fr.Entries() {
		if key != s.commandChannel {
			continue
		}
		for sample := range sr.Samples() {
			var cmd task.Command
			if err := json.Unmarshal(sample, &cmd); err != nil {
				return nil, errors.Wrapf(
					validate.ErrValidation,
					"invalid command: %s",
					err,
				)
			}
			if mayNeedAccess(cmd) {
				cmds = append(cmds, cmd)
			}
		}
	}
	return cmds, nil
}

// allowedActions returns the checks of the update and create access of the subject.
func (s *Service) allowedActions(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
) (map[access.Action]func(resource.ID) bool, error) {
	policies, err := s.cfg.RBAC.NewEnforcer(snap).Policies(ctx, subject)
	if err != nil {
		return nil, err
	}
	return map[access.Action]func(resource.ID) bool{
		access.ActionUpdate: rbac.Allows(subject, policies, access.ActionUpdate),
		access.ActionCreate: rbac.Allows(subject, policies, access.ActionCreate),
	}, nil
}
