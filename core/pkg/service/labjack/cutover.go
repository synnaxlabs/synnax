// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/versions"
	tasklegacy "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/legacy"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	configlegacy "github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyMigration first switches off the outputs that a 0.62 Driver never drove, and
// gives the entries of the stored tasks the channels that only the port maps of their
// devices hold. It then moves each LabJack device of the legacy device table into the
// device table, under legacy.TypedKey of its key. Each moved device keeps its status. A
// device whose properties do not decode or whose typed row is invalid is dropped. Every
// LabJack device leaves the legacy table.
func (s *Service) legacyMigration(
	devices *legacy.Service,
	statuses *status.Service,
	channels *channel.Service,
) gorp.Migration {
	return migrate.New(
		"v63_labjack_typed_devices",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []legacy.Device
			if err := gorp.BindValues(
				devices.NewRetrieve().
					Where(gorp.Match[legacy.Key, *legacy.Device](func(
						_ gorp.Context,
						d *legacy.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, "LabJack"), nil
					})),
				&rows,
			).Exec(ctx, tx); err != nil {
				return err
			}
			if err := disableReplaced(ctx, tx, ins); err != nil {
				return err
			}
			if err := fillFromPorts(ctx, tx, channels, rows); err != nil {
				return err
			}
			paired, err := pairedPorts(ctx, tx)
			if err != nil {
				return err
			}
			var renames legacy.Renames
			for _, d := range rows {
				if err := s.move(
					ctx, tx, ins, statuses, channels, d, paired[legacy.TypedKey(d.Key)],
					&renames,
				); err != nil {
					return err
				}
				if err := devices.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			return renames.Report(ctx, tx, ins, statuses)
		},
	)
}

// legacyIdentifier is a frozen copy of the pattern that a 0.62 Core accepts for the
// identifier of a LabJack device.
var legacyIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{1,11}$`)

// legacyModels maps each LJM device type that a 0.62 Core stores to its model.
var legacyModels = map[string]device.Model{
	"LJM_dtT4": device.ModelT4,
	"LJM_dtT7": device.ModelT7,
	"LJM_dtT8": device.ModelT8,
}

type legacyPair struct {
	Command channel.Key `json:"command"`
	State   channel.Key `json:"state"`
}

// legacyProperties is a frozen copy of the properties of a LabJack device in the legacy
// device table, as the Console of a 0.59 to 0.62 Core writes them.
type legacyProperties struct {
	Identifier string `json:"identifier"`
	AI         struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"AI"`
	AO struct {
		Channels map[string]legacyPair `json:"channels"`
	} `json:"AO"`
	DI struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"DI"`
	DO struct {
		Channels map[string]legacyPair `json:"channels"`
	} `json:"DO"`
}

// dropChannels removes the channels of next that no longer exist, with a warning.
func (s *Service) dropChannels(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	channels *channel.Service,
	d legacy.Device,
	next *device.Device,
) error {
	dropped, err := s.Devices.DropDangling(ctx, tx, next)
	if err != nil {
		return err
	}
	exists := func(k channel.Key) (bool, error) {
		return channels.NewRetrieve().Where(channel.MatchKeys(k)).Exists(ctx, tx)
	}
	missing, err := dropMissing(next, exists)
	if err != nil {
		return err
	}
	if dropped || missing {
		ins.L.Warn(
			"dropped channels that no longer exist from a LabJack device",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	return nil
}

func (s *Service) move(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
	channels *channel.Service,
	d legacy.Device,
	paired map[channel.Key]set.Set[string],
	renames *legacy.Renames,
) error {
	next, unknown, err := typedDevice(d)
	if err != nil {
		return legacy.Drop(ctx, tx, ins, statuses, d, err.Error())
	}
	if err = s.dropChannels(ctx, tx, ins, channels, d, &next); err != nil {
		return err
	}
	dropPorts(ins, d, &next, paired)
	var found []device.Device
	if err = s.Devices.NewRetrieve().
		Where(device.MatchSerials(next.Serial)).
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.Devices.NewWriter(tx).WithRenameIfTaken(true)
	next.Key = legacy.TypedKey(d.Key)
	if next.Group, err = legacy.KeepGroup(
		ctx, tx, ins, d, resource.TypeLabjackDevice, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if err = w.Create(ctx, &next); err != nil {
		if errors.Is(err, validate.ErrValidation) {
			return legacy.Drop(ctx, tx, ins, statuses, d, err.Error())
		}
		return err
	}
	renames.Add(next.ResourceID(), d.Name, next.Name)
	d.Name = next.Name
	if len(found) > 0 && found[0].Key != next.Key {
		if err = w.Delete(ctx, found[0].Key); err != nil {
			return err
		}
	}
	if err = legacy.ReportPorts(ctx, tx, statuses, d, unknown); err != nil {
		return err
	}
	return legacy.CarryStatus[device.StatusDetails](
		ctx, tx, statuses, d.Key, next.ResourceID(),
	)
}

// dropPorts drops from next, the typed form of d, each port whose pin has another role
// and each port that repeats a channel, and logs them. paired holds the ports that a
// channel is paired with.
func dropPorts(
	ins alamos.Instrumentation,
	d legacy.Device,
	next *device.Device,
	paired map[channel.Key]set.Set[string],
) {
	if shared := resolvePins(next); len(shared) > 0 {
		ins.L.Warn(
			"dropped LabJack ports whose pin has another role",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.Strings("ports", shared),
		)
	}
	for _, pc := range dropRepeats(next, paired) {
		ins.L.Warn(
			"dropped a LabJack port that repeats the channel of another port",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.String("port", pc.Port),
			zap.Uint32("channel", uint32(pc.Channel)),
		)
	}
}

// modelPort is the type of the ports of one kind that a model has.
type modelPort interface {
	~string
	IsValid() bool
}

// inputs converts legacy inputs. It leaves out each port that the model does not have,
// and adds it to unknown.
func inputs[P modelPort](
	channels map[string]channel.Key,
	unknown *[]string,
) map[P]channel.Key {
	out := make(map[P]channel.Key, len(channels))
	for port, ch := range channels {
		if P(port).IsValid() {
			out[P(port)] = ch
		} else {
			*unknown = append(*unknown, port)
		}
	}
	return out
}

// outputs converts legacy command and state pairs. A pair with no command channel is
// not configured, so it is left out. It treats a port that the model does not have as
// inputs does.
func outputs[P modelPort](
	pairs map[string]legacyPair,
	unknown *[]string,
) map[P]channel.CommandStatePair {
	out := make(map[P]channel.CommandStatePair, len(pairs))
	for port, p := range pairs {
		if p.Command == 0 {
			continue
		}
		if !P(port).IsValid() {
			*unknown = append(*unknown, port)
			continue
		}
		out[P(port)] = channel.CommandStatePair{
			Command: p.Command,
			State:   lo.EmptyableToPtr(p.State),
		}
	}
	return out
}

// connection maps the LJM connection type that a 0.62 Driver stores as the location of
// a LabJack device.
func connection(location string) device.Connection {
	switch {
	case strings.Contains(location, "WIFI"):
		return device.ConnectionWifi
	case strings.Contains(location, "TCP"),
		strings.Contains(location, "ETHERNET"),
		strings.Contains(location, "NETWORK"):
		return device.ConnectionEthernet
	default:
		return device.ConnectionUSB
	}
}

// mux80 reports whether a T7 reads a port that only a Mux80 provides.
func mux80[P ~string](channels map[P]channel.Key) bool {
	for port := range channels {
		n, err := strconv.Atoi(strings.TrimPrefix(string(port), "AIN"))
		if err == nil && n >= 48 && n <= 127 {
			return true
		}
	}
	return false
}

// typedDevice converts the legacy device d into a LabJack device with no key. An
// identifier that a 0.62 Core would refuse is cleared. It also returns the ports that
// it leaves out because the model does not have them.
func typedDevice(d legacy.Device) (device.Device, []string, error) {
	var p legacyProperties
	if err := legacy.Decode(d, &p); err != nil {
		return device.Device{}, nil, err
	}
	serial, err := strconv.ParseUint(d.Key, 10, 32)
	if err != nil {
		return device.Device{}, nil, errors.Wrapf(
			validate.ErrValidation, "key %q is not a serial number", d.Key,
		)
	}
	model, ok := legacyModels[d.Model]
	if !ok {
		return device.Device{}, nil, errors.Wrapf(
			validate.ErrValidation, "unknown model %q", d.Model,
		)
	}
	next := device.Device{
		Rack:       d.Rack,
		Name:       d.Name,
		Serial:     uint32(serial),
		Connection: connection(d.Location),
		Model:      model,
	}
	if legacyIdentifier.MatchString(p.Identifier) {
		next.Identifier = p.Identifier
	}
	var unknown []string
	switch model {
	case device.ModelT4:
		next.Ports.Variant = device.T4Ports{
			AnalogInput:   inputs[device.T4AnalogInputPort](p.AI.Channels, &unknown),
			AnalogOutput:  outputs[device.AnalogOutputPort](p.AO.Channels, &unknown),
			DigitalInput:  inputs[device.T4DigitalPort](p.DI.Channels, &unknown),
			DigitalOutput: outputs[device.T4DigitalPort](p.DO.Channels, &unknown),
		}
	case device.ModelT7:
		next.Ports.Variant = device.T7Ports{
			AnalogInput:   inputs[device.T7AnalogInputPort](p.AI.Channels, &unknown),
			AnalogOutput:  outputs[device.AnalogOutputPort](p.AO.Channels, &unknown),
			DigitalInput:  inputs[device.T7DigitalPort](p.DI.Channels, &unknown),
			DigitalOutput: outputs[device.T7DigitalPort](p.DO.Channels, &unknown),
		}
	case device.ModelT8:
		next.Ports.Variant = device.T8Ports{
			AnalogInput:   inputs[device.T8AnalogInputPort](p.AI.Channels, &unknown),
			AnalogOutput:  outputs[device.AnalogOutputPort](p.AO.Channels, &unknown),
			DigitalInput:  inputs[device.T8DigitalPort](p.DI.Channels, &unknown),
			DigitalOutput: outputs[device.T8DigitalPort](p.DO.Channels, &unknown),
		}
	default:
		panic(errors.Newf("labjack: unknown model %q", model))
	}
	return next, unknown, nil
}

// resolvePins removes the ports that a 0.62 Console leaves behind when a pin takes
// another role: an input on a pin that is also an output, a T4 analog input on a pin
// that is also digital, and a T7 digital port that addresses an attached Mux80. A T7
// has a Mux80 when it reads a port that only a Mux80 provides. It returns the ports it
// removed.
func resolvePins(d *device.Device) []string {
	switch p := d.Ports.Variant.(type) {
	case device.T4Ports:
		shared := dropInputs(p.DigitalInput, p.DigitalOutput)
		for port := range p.AnalogInput {
			dio := device.T4DigitalPort("DIO" + strings.TrimPrefix(string(port), "AIN"))
			_, in := p.DigitalInput[dio]
			_, out := p.DigitalOutput[dio]
			if in || out {
				delete(p.AnalogInput, port)
				shared = append(shared, string(port))
			}
		}
		return shared
	case device.T7Ports:
		shared := dropInputs(p.DigitalInput, p.DigitalOutput)
		p.Mux80Attached = mux80(p.AnalogInput)
		d.Ports.Variant = p
		if !p.Mux80Attached {
			return shared
		}
		for _, port := range []device.T7DigitalPort{
			device.T7DigitalPortDio20,
			device.T7DigitalPortDio21,
			device.T7DigitalPortDio22,
		} {
			_, in := p.DigitalInput[port]
			_, out := p.DigitalOutput[port]
			if in || out {
				delete(p.DigitalInput, port)
				delete(p.DigitalOutput, port)
				shared = append(shared, string(port))
			}
		}
		return shared
	case device.T8Ports:
		return dropInputs(p.DigitalInput, p.DigitalOutput)
	}
	return nil
}

func dropInputs[P ~string](
	inputs map[P]channel.Key,
	outputs map[P]channel.CommandStatePair,
) []string {
	var shared []string
	for port := range inputs {
		if _, ok := outputs[port]; ok {
			delete(inputs, port)
			shared = append(shared, string(port))
		}
	}
	return shared
}

// dropMissing removes each output of d whose command channel does not exist.
// DropDangling cannot remove these. It reports whether it removed one.
func dropMissing(
	d *device.Device,
	exists func(channel.Key) (bool, error),
) (bool, error) {
	switch p := d.Ports.Variant.(type) {
	case device.T4Ports:
		return dropOutputs(p.AnalogOutput, p.DigitalOutput, exists)
	case device.T7Ports:
		return dropOutputs(p.AnalogOutput, p.DigitalOutput, exists)
	case device.T8Ports:
		return dropOutputs(p.AnalogOutput, p.DigitalOutput, exists)
	}
	return false, nil
}

// dropOutputs removes each analog and digital output whose command channel does not
// exist. It reports whether it removed one.
func dropOutputs[A, D comparable](
	analog map[A]channel.CommandStatePair,
	digital map[D]channel.CommandStatePair,
	exists func(channel.Key) (bool, error),
) (bool, error) {
	droppedAnalog, err := dropCommands(analog, exists)
	if err != nil {
		return false, err
	}
	droppedDigital, err := dropCommands(digital, exists)
	if err != nil {
		return false, err
	}
	return droppedAnalog || droppedDigital, nil
}

func dropCommands[P comparable](
	outputs map[P]channel.CommandStatePair,
	exists func(channel.Key) (bool, error),
) (bool, error) {
	dropped := false
	for port, pair := range outputs {
		ok, err := exists(pair.Command)
		if err != nil {
			return false, err
		}
		if !ok {
			delete(outputs, port)
			dropped = true
		}
	}
	return dropped, nil
}

// dropRepeats keeps one port of each channel that several ports of d write into, which
// the 0.62 Python client stores when a script moves a channel to another port. The port
// that a task pairs with the channel wins, then the first in port order. It returns the
// ports it removed the channel from.
func dropRepeats(
	d *device.Device,
	paired map[channel.Key]set.Set[string],
) []device.PortChannel {
	holders := make(map[channel.Key][]device.PortChannel)
	var order []channel.Key
	for _, pc := range device.PortChannels(d.Ports.Variant) {
		if pc.Channel == 0 {
			continue
		}
		if _, ok := holders[pc.Channel]; !ok {
			order = append(order, pc.Channel)
		}
		holders[pc.Channel] = append(holders[pc.Channel], pc)
	}
	var dropped []device.PortChannel
	for _, ch := range order {
		ports := holders[ch]
		if len(ports) < 2 {
			continue
		}
		slices.SortStableFunc(ports, func(a, b device.PortChannel) int {
			return device.ComparePorts(a.Port, b.Port)
		})
		keep := max(0, slices.IndexFunc(ports, func(pc device.PortChannel) bool {
			return paired[ch].Contains(pc.Port)
		}))
		for i, pc := range ports {
			if i != keep {
				pc.Drop()
				dropped = append(dropped, pc)
			}
		}
	}
	return dropped
}

// portPairs holds, by device, the ports that tasks pair with each channel.
type portPairs map[device.Key]map[channel.Key]set.Set[string]

func (p portPairs) add(dev *device.Key, ch channel.Key, port string) {
	if dev == nil || ch == 0 {
		return
	}
	if p[*dev] == nil {
		p[*dev] = make(map[channel.Key]set.Set[string])
	}
	if p[*dev][ch] == nil {
		p[*dev][ch] = make(set.Set[string])
	}
	p[*dev][ch].Add(port)
}

func (p portPairs) addRead(c ReadConfig) {
	for _, ch := range c.Channels {
		b := ch.Base()
		p.add(c.Device, b.Channel, b.Port)
	}
}

func (p portPairs) addWrite(c WriteConfig) {
	for _, ch := range c.Channels {
		b := ch.Base()
		p.add(c.Device, b.StateChannel, b.Port)
	}
}

// pairedPorts returns, by device, the ports that the LabJack read and write tasks that
// are not snapshots pair with each channel. Before the task migrations move the configs
// into their tables, it decodes each inline config as its table decodes a legacy
// config, and skips one that does not decode.
func pairedPorts(ctx context.Context, tx gorp.Tx) (portPairs, error) {
	// The devices have no typed row to read a model from yet, and the pairs need none.
	ctx = v4.WithFitDeferred(ctx)
	tasks, err := taskversions.Unmigrated(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make(portPairs)
	snapshots := make(set.Set[uuid.UUID])
	for _, t := range tasks {
		if t.Snapshot {
			snapshots.Add(t.Key)
			continue
		}
		switch t.Type {
		case "labjack_read":
			if c, ok := decodeLegacy(
				ctx, tasklegacy.Read, versions.ReadConfigLadder, t.Config,
			); ok {
				out.addRead(c)
			}
		case "labjack_write":
			if c, ok := decodeLegacy(
				ctx, tasklegacy.Write, versions.WriteConfigLadder, t.Config,
			); ok {
				out.addWrite(c)
			}
		}
	}
	reads, err := storedConfigs[v3.ReadConfig](
		ctx, tx, snapshots, v4.MigrateReadConfig,
	)
	if err != nil {
		return nil, err
	}
	writes, err := storedConfigs[v3.WriteConfig](
		ctx, tx, snapshots, v4.MigrateWriteConfig,
	)
	if err != nil {
		return nil, err
	}
	for _, c := range reads {
		out.addRead(c)
	}
	for _, c := range writes {
		out.addWrite(c)
	}
	return out, nil
}

// storedConfigs returns the task configs in the table of O whose tasks are not
// snapshots, lifted to the current shape. The cutover runs before the config
// migrations, so the table still holds the shape of the last stable release.
func storedConfigs[O any, E interface {
	*O
	gorp.Entry[uuid.UUID]
}, C any](
	ctx context.Context,
	tx gorp.Tx,
	snapshots set.Set[uuid.UUID],
	lift func(context.Context, O) (C, error),
) ([]C, error) {
	var stored []O
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, E]().
		Where(gorp.Match(func(_ gorp.Context, c E) (bool, error) {
			return !snapshots.Contains(c.GorpKey()), nil
		})), &stored).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	configs := make([]C, 0, len(stored))
	for _, o := range stored {
		c, err := lift(ctx, o)
		if err != nil {
			return nil, err
		}
		configs = append(configs, c)
	}
	return configs, nil
}

func decodeLegacy[E any](
	ctx context.Context,
	rewrite configlegacy.Rewrite,
	ladder imex.Ladder[E],
	data msgpack.EncodedJSON,
) (E, bool) {
	if rewrite.Validate != nil && rewrite.Validate(data) != nil {
		var zero E
		return zero, false
	}
	e, err := ladder.Decode(ctx, ladder.First, rewrite.Apply(data))
	return e, err == nil
}
