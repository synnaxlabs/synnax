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
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/file"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/logix"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tcp"
	"github.com/synnaxlabs/synnax/pkg/service/udp"
	"github.com/synnaxlabs/synnax/pkg/service/websocket"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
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
	can.ScanTaskType: {
		target:   resource.TypeCANBus,
		fromArgs: isType("test_connection"),
	},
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
	mqtt.ScanTaskType: {target: resource.TypeMqttBroker, fromArgs: testOrGrant},
	rtsp.ScanTaskType: {target: resource.TypeRTSPCamera, fromArgs: testOrGrant},
	sift.ScanTaskType: {
		target:   resource.TypeSiftEnvironment,
		fromArgs: testOrGrant,
	},
	opcua.ScanTaskType: {target: resource.TypeOPCUAServer, fromArgs: opcuaFromArgs},
	serial.ScanTaskType: {
		target:   resource.TypeSerialPort,
		fromArgs: isType("test_connection"),
	},
	tcp.ScanTaskType: {
		target:   resource.TypeTCPServer,
		fromArgs: isType("test_connection"),
	},
	udp.ScanTaskType: {
		target:   resource.TypeUDPSocket,
		fromArgs: isType("test_connection"),
	},
	websocket.ScanTaskType: {
		target:   resource.TypeWebsocketServer,
		fromArgs: testOrGrant,
	},
}

// actsOn maps each task type to its commands that change, or read files from, something
// that a record stands for: a device, or the Driver of a rack and its computer. Each
// function returns the record. Create access on a target does not cover these commands.
var actsOn = map[string]map[string]func(task.Task, task.Command) (resource.ID, error){
	ethercat.ScanTaskType: {
		"set_standalone":          slaveArg,
		"disable_dewesoft_filter": rackOf,
	},
	file.BrowserTaskType: {"list": rackOf},
	opcua.ScanTaskType:   {"regenerate_certificate": rackOf},
}

// slaveArg returns the EtherCAT slave that the "device" argument of cmd names.
func slaveArg(_ task.Task, cmd task.Command) (resource.ID, error) {
	device, _ := cmd.Args["device"].(string)
	key, err := uuid.Parse(device)
	if err != nil {
		return resource.ID{}, errors.Wrapf(
			validate.ErrValidation,
			"command %s names no EtherCAT device: %q",
			cmd.Type,
			device,
		)
	}
	return slave.ResourceID(key), nil
}

// rackOf returns the rack of t, or the type of all racks when t is on none.
func rackOf(t task.Task, _ task.Command) (resource.ID, error) {
	if t.Rack == nil {
		return resource.ID{Type: resource.TypeRack}, nil
	}
	return t.Rack.ResourceID(), nil
}

// ActsOn returns the record that a subject needs update access on to run cmd on t, and
// false when cmd needs none. It returns a validation error when cmd does not name its
// record.
func ActsOn(t task.Task, cmd task.Command) (resource.ID, bool, error) {
	record, ok := actsOn[t.Type][cmd.Type]
	if !ok {
		return resource.ID{}, false, nil
	}
	id, err := record(t, cmd)
	return id, err == nil, err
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

// testOrGrant returns whether cmd is a connection test or carries a grant. The other
// commands of its scan tasks name a stored record.
func testOrGrant(cmd task.Command) bool {
	return hasGrant(cmd) || cmd.Type == "test_connection"
}

// httpFromArgs returns whether an HTTP scan command sends a request that its arguments
// give. A sample names a stored server, but its arguments give the method, path, and
// body.
func httpFromArgs(cmd task.Command) bool {
	return testOrGrant(cmd) || cmd.Type == "sample"
}

// mayNeedAccess returns whether cmd needs an access check on a task of some type.
func mayNeedAccess(cmd task.Command) bool {
	for _, cmds := range actsOn {
		if _, ok := cmds[cmd.Type]; ok {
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
// the subject may not send. A command that ActsOn covers needs update access on the
// record that it returns. A command that connects to a target or sends a request that
// its arguments give needs update access on the task or create access on the target
// type. Either command needs update access on the task when the task does not exist. A
// sample on the command channel that is not a command is a validation error.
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
			need, err := s.accessNeed(ctx, snap, cmd)
			if err != nil {
				return err
			}
			if need == (commandAccess{}) {
				continue
			}
			if allowed == nil {
				if allowed, err = s.allowedActions(ctx, snap, subject); err != nil {
					return err
				}
			}
			if err = need.check(subject, allowed); err != nil {
				return err
			}
		}
		return nil
	})
}

// commandAccess is the access that a subject needs to send a command. It is zero for a
// command that any subject can send.
type commandAccess struct {
	// record is the record that needs update access, or zero for none.
	record resource.ID
	// task is the task that needs update access, or zero for none.
	task resource.ID
	// target is the type whose create access replaces the access on task, or empty for
	// none.
	target resource.Type
}

// accessNeed returns the access that cmd needs, by its task in snap. It returns a
// validation error when cmd does not name the record that it acts on.
func (s *Service) accessNeed(
	ctx context.Context,
	snap gorp.Snapshot,
	cmd task.Command,
) (commandAccess, error) {
	var t task.Task
	err := s.cfg.Task.NewRetrieve().
		Where(task.MatchKeys(cmd.Task)).
		Entry(&t).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return commandAccess{task: task.ResourceID(cmd.Task)}, nil
	}
	if err != nil {
		return commandAccess{}, err
	}
	record, acts, err := ActsOn(t, cmd)
	if err != nil {
		return commandAccess{}, err
	}
	var need commandAccess
	if acts {
		need.record = record
	}
	if p, ok := probes[t.Type]; ok && p.fromArgs(cmd) {
		need.task, need.target = task.ResourceID(cmd.Task), p.target
	}
	return need, nil
}

// check returns an error wrapping access.ErrDenied when allowed, the checks of the
// access of subject, does not cover a.
func (a commandAccess) check(
	subject resource.ID,
	allowed map[access.Action]func(resource.ID) bool,
) error {
	update, create := allowed[access.ActionUpdate], allowed[access.ActionCreate]
	if a.record != (resource.ID{}) && !update(a.record) {
		return access.Denied(subject, access.ActionUpdate, a.record)
	}
	if a.task == (resource.ID{}) || update(a.task) ||
		(a.target != "" && create(resource.ID{Type: a.target})) {
		return nil
	}
	return access.Denied(subject, access.ActionUpdate, a.task)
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
	rights, err := s.cfg.RBAC.NewEnforcer(snap).Rights(ctx, subject)
	if err != nil {
		return nil, err
	}
	return map[access.Action]func(resource.ID) bool{
		access.ActionUpdate: rights.Allowed(access.ActionUpdate),
		access.ActionCreate: rights.Allowed(access.ActionCreate),
	}, nil
}
