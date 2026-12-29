// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	devicev2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyMigration moves each NI device of the legacy device table into the chassis or
// device table, by its is_chassis property, under legacy.TypedKey of its key. Each
// moved device keeps its status. Of the ports of a device that write into one channel,
// the first in port number order keeps it. A device with no resource name takes its key
// as one. A device whose properties do not decode, whose rack does not exist, whose
// typed row is invalid, or that is simulated and shares its resource name on its rack
// is dropped. Every NI device leaves the legacy table. Before the move, each task entry
// with no channel takes the one that the port map of its device holds.
func (s *Service) legacyMigration(
	devices *legacy.Service,
	statuses *status.Service,
) gorp.Migration {
	return migrate.New(
		"v63_ni_typed_devices",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			c := cutover{
				tx:       tx,
				ins:      ins,
				svc:      s,
				statuses: statuses,
				chassis:  make(map[legacy.Key]chassis.Key),
				moved:    make(set.Set[uuid.UUID]),
				renames:  new(legacy.Renames),
			}
			if err := c.run(ctx, devices); err != nil {
				return err
			}
			return c.renames.Report(ctx, tx, ins, statuses)
		},
	)
}

// legacyIdentifier is a frozen copy of the pattern that a 0.62 Core accepts for the
// identifier of an NI device.
var legacyIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{1,11}$`)

// legacyTemperatureKey is the analog input channel key of the built-in temperature
// sensor in the properties of a legacy NI device.
const legacyTemperatureKey = "board_temp_sensor"

type legacyInputs struct {
	Channels map[string]channel.Key `json:"channels"`
}

type legacyPair struct {
	Command channel.Key `json:"command"`
	State   channel.Key `json:"state"`
}

type legacyPairs struct {
	Channels map[string]legacyPair `json:"channels"`
}

// legacyProperties is a frozen copy of the properties of an NI device in the legacy
// device table, as the Driver and the Console of a 0.59 to 0.62 Core write them.
type legacyProperties struct {
	IsSimulated   bool         `json:"is_simulated"`
	IsChassis     bool         `json:"is_chassis"`
	ResourceName  string       `json:"resource_name"`
	Identifier    string       `json:"identifier"`
	AnalogInput   legacyInputs `json:"analog_input"`
	AnalogOutput  legacyPairs  `json:"analog_output"`
	CounterInput  legacyInputs `json:"counter_input"`
	DigitalInput  legacyInputs `json:"digital_input"`
	DigitalOutput legacyPairs  `json:"digital_output"`
	// Hardware is what a 0.62 Driver read from DAQmx about the device.
	Hardware jsontext.Value `json:"hardware"`
}

// sharedResourceName is the reason that drops the second of two simulated records.
const sharedResourceName = "another simulated device of the rack has its resource name"

type cutover struct {
	tx       gorp.Tx
	ins      alamos.Instrumentation
	svc      *Service
	statuses *status.Service
	chassis  map[legacy.Key]chassis.Key
	// moved holds the key of each record that the move made.
	moved   set.Set[uuid.UUID]
	renames *legacy.Renames
}

func (c cutover) run(ctx context.Context, devices *legacy.Service) error {
	var rows []legacy.Device
	if err := gorp.BindValues(
		devices.NewRetrieve().
			Where(gorp.Match[legacy.Key, *legacy.Device](func(_ gorp.Context, d *legacy.Device) (
				bool,
				error,
			) {
				return strings.EqualFold(d.Make, "NI"), nil
			})),
		&rows,
	).Exec(ctx, c.tx); err != nil || len(rows) == 0 {
		return err
	}
	if err := fillFromPorts(ctx, c.tx, c.svc.channels, rows); err != nil {
		return err
	}
	props := make([]legacyProperties, len(rows))
	decoded := make([]bool, len(rows))
	for i, d := range rows {
		if err := legacy.Decode(d, &props[i]); err != nil {
			if err = c.drop(ctx, d, err.Error()); err != nil {
				return err
			}
			continue
		}
		exists, err := gorp.NewRetrieve[rack.Key, *rack.Rack]().
			Where(gorp.MatchKeys[rack.Key, *rack.Rack](d.Rack)).
			Exists(ctx, c.tx)
		if err != nil {
			return err
		}
		if !exists {
			if err = c.drop(ctx, d, "its rack does not exist"); err != nil {
				return err
			}
			continue
		}
		// The Python client of v0.62.1 stored no resource name.
		props[i].ResourceName = cmp.Or(props[i].ResourceName, d.Key)
		decoded[i] = true
	}
	if err := c.moveRows(ctx, rows, props, decoded); err != nil {
		return err
	}
	for _, d := range rows {
		if err := devices.Delete(ctx, c.tx, d.Key); err != nil {
			return err
		}
	}
	return nil
}

// moveRows moves each of rows that decoded marks, whose properties props holds. The
// chassis move first, since a module names its chassis.
func (c cutover) moveRows(
	ctx context.Context,
	rows []legacy.Device,
	props []legacyProperties,
	decoded []bool,
) error {
	for i, d := range rows {
		if decoded[i] && props[i].IsChassis {
			if err := c.moveChassis(ctx, d, props[i]); err != nil {
				return err
			}
		}
	}
	for i, d := range rows {
		if decoded[i] && !props[i].IsChassis {
			if err := c.moveDevice(ctx, d, props[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c cutover) drop(ctx context.Context, d legacy.Device, reason string) error {
	return legacy.Drop(ctx, c.tx, c.ins, c.statuses, d, reason)
}

func serialOf(d legacy.Device, p legacyProperties) string {
	if p.IsSimulated {
		return ""
	}
	return d.Key
}

func (c cutover) moveChassis(
	ctx context.Context,
	d legacy.Device,
	p legacyProperties,
) error {
	next := chassis.Chassis{
		Rack:         d.Rack,
		Name:         d.Name,
		Serial:       serialOf(d, p),
		ResourceName: p.ResourceName,
		Model:        d.Model,
	}
	if err := next.Validate(); err != nil {
		return c.drop(ctx, d, err.Error())
	}
	var found []chassis.Chassis
	if err := c.svc.Chassis.NewRetrieve().
		Where(matchChassis(next)).
		Entries(&found).
		Exec(ctx, c.tx); err != nil {
		return err
	}
	w := c.svc.Chassis.NewWriter(c.tx).WithRenameIfTaken(true)
	var modules []device.Device
	if len(found) > 0 {
		if c.moved.Contains(found[0].Key) {
			return c.drop(ctx, d, sharedResourceName)
		}
		found[0].Name = next.Name
		next = found[0]
		var err error
		if modules, err = c.detachModules(ctx, next.Key); err != nil {
			return err
		}
		if err := w.Delete(ctx, next.Key); err != nil {
			return err
		}
	}
	g, err := legacy.KeepGroup(
		ctx, c.tx, c.ins, d, resource.TypeNIChassis, next.Rack.ResourceID(),
	)
	if err != nil {
		return err
	}
	next.Key, next.Group = legacy.TypedKey(d.Key), g
	if err := w.Create(ctx, &next); err != nil {
		return err
	}
	c.renames.Add(next.ResourceID(), d.Name, next.Name)
	if err := c.setChassis(ctx, modules, &next.Key); err != nil {
		return err
	}
	c.chassis[d.Key] = next.Key
	c.moved.Add(next.Key)
	return legacy.CarryStatus[chassis.StatusDetails](
		ctx, c.tx, c.statuses, d.Key, next.ResourceID(),
	)
}

// matchChassis matches the stored chassis that is the same hardware as c. Simulated
// hardware has no serial, and matches by resource name only on its own rack.
func matchChassis(c chassis.Chassis) chassis.Filter {
	if c.Serial != "" {
		return chassis.MatchSerials(c.Serial)
	}
	return chassis.And(
		chassis.MatchResourceNames(c.ResourceName),
		chassis.MatchRacks(c.Rack),
		chassis.MatchSerials(""),
	)
}

// hardware decodes raw, the hardware that a 0.62 Driver stored for d. It drops a value
// that does not decode or is invalid, with a warning, as the Driver reads it again.
func (c cutover) hardware(d legacy.Device, raw jsontext.Value) *device.Hardware {
	if len(raw) == 0 || raw.Kind() == 'n' {
		return nil
	}
	var h device.Hardware
	err := json.Unmarshal(raw, &h)
	// A 0.62 Driver stored 0 for a device with no minimum rate.
	if err == nil && h.AIMinRate != nil && *h.AIMinRate == 0 {
		h.AIMinRate = nil
	}
	if err == nil {
		err = h.Validate()
	}
	if err != nil {
		c.ins.L.Warn(
			"dropped the hardware of an NI device that does not decode",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.Error(err),
		)
		return nil
	}
	return &h
}

// detachModules takes the typed devices out of the chassis with key, so that deleting
// the chassis does not delete them. It returns the devices it took out.
func (c cutover) detachModules(
	ctx context.Context,
	key chassis.Key,
) ([]device.Device, error) {
	var modules []device.Device
	if err := c.svc.Devices.NewRetrieve().
		Where(device.MatchChassisList(key)).
		Entries(&modules).
		Exec(ctx, c.tx); err != nil {
		return nil, err
	}
	return modules, c.setChassis(ctx, modules, nil)
}

func (c cutover) setChassis(
	ctx context.Context,
	modules []device.Device,
	key *chassis.Key,
) error {
	w := c.svc.Devices.NewWriter(c.tx)
	for _, m := range modules {
		if err := w.Update(ctx, m.Key, func(d device.Device) (device.Device, error) {
			d.Chassis = key
			return d, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (c cutover) moveDevice(
	ctx context.Context,
	d legacy.Device,
	p legacyProperties,
) error {
	next, unknown := typedDevice(d, p)
	next.Hardware = c.hardware(d, p.Hardware)
	if d.Parent != nil {
		if key, ok := c.chassis[*d.Parent]; ok {
			next.Chassis = &key
		}
	}
	dropped, err := c.svc.Devices.DropDangling(ctx, c.tx, &next)
	if err != nil {
		return err
	}
	if dropped {
		c.ins.L.Warn(
			"dropped channels that no longer exist from an NI device",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	for _, pc := range devicev2.DropRepeats(&next) {
		devicev2.LogDroppedRepeat(c.ins, d.Key, d.Name, pc)
	}
	if err = next.Validate(); err != nil {
		return c.drop(ctx, d, err.Error())
	}
	w := c.svc.Devices.NewWriter(c.tx).WithRenameIfTaken(true)
	taken, err := c.replaceFound(ctx, w, &next)
	if err != nil {
		return err
	}
	if taken {
		return c.drop(ctx, d, sharedResourceName)
	}
	holder := next.Rack.ResourceID()
	if next.Chassis != nil {
		holder = chassis.ResourceID(*next.Chassis)
	}
	if next.Group, err = legacy.KeepGroup(
		ctx, c.tx, c.ins, d, resource.TypeNIDevice, holder,
	); err != nil {
		return err
	}
	next.Key = legacy.TypedKey(d.Key)
	if err := w.Create(ctx, &next); err != nil {
		return err
	}
	c.moved.Add(next.Key)
	c.renames.Add(next.ResourceID(), d.Name, next.Name)
	d.Name = next.Name
	if err := legacy.ReportPorts(ctx, c.tx, c.statuses, d, unknown); err != nil {
		return err
	}
	return legacy.CarryStatus[device.StatusDetails](
		ctx, c.tx, c.statuses, d.Key, next.ResourceID(),
	)
}

// replaceFound deletes the stored device with the hardware of next, if there is one,
// and gives next its hardware and alias.
func (c cutover) replaceFound(
	ctx context.Context,
	w device.Writer,
	next *device.Device,
) (taken bool, err error) {
	var found []device.Device
	if err = c.svc.Devices.NewRetrieve().
		Where(sameHardware(*next)).
		Entries(&found).
		Exec(ctx, c.tx); err != nil {
		return false, err
	}
	if len(found) == 0 {
		return false, nil
	}
	if c.moved.Contains(found[0].Key) {
		return true, nil
	}
	if found[0].Hardware != nil {
		next.Hardware = found[0].Hardware
	}
	if found[0].Alias != "" {
		next.Alias = found[0].Alias
	}
	return false, w.Delete(ctx, found[0].Key)
}

// sameHardware matches typed devices with the serial of d. Simulated hardware has no
// serial, so it matches by resource name on the rack of d.
func sameHardware(d device.Device) device.Filter {
	if d.Serial != nil {
		return device.MatchSerials(*d.Serial)
	}
	return device.And(
		device.MatchResourceNames(d.ResourceName),
		device.MatchRacks(d.Rack),
		device.MatchHasSerial(false),
	)
}

func optional(k channel.Key) *channel.Key {
	if k == 0 {
		return nil
	}
	return &k
}

func port(key string) (uint16, error) {
	n, err := strconv.ParseUint(key, 10, 16)
	if err != nil {
		return 0, validate.Errorf("a port is not a number")
	}
	return uint16(n), nil
}

func line(key string) (uint16, uint8, error) {
	p, l, ok := strings.Cut(key, "l")
	if !ok {
		return 0, 0, validate.Errorf("a digital line has no port")
	}
	pn, err := port(p)
	if err != nil {
		return 0, 0, err
	}
	ln, err := strconv.ParseUint(l, 10, 8)
	if err != nil {
		return 0, 0, validate.Errorf("a digital line is not a number")
	}
	return pn, uint8(ln), nil
}

// typedDevice converts the legacy device d with properties p into an NI device with no
// key. An identifier that a 0.62 Core would refuse is cleared. It also returns the
// ports that it leaves out because their keys are not port numbers.
func typedDevice(d legacy.Device, p legacyProperties) (device.Device, []string) {
	var unknown []string
	next := device.Device{
		Rack:          d.Rack,
		Name:          d.Name,
		ResourceName:  p.ResourceName,
		Alias:         d.Location,
		Model:         d.Model,
		AnalogInput:   device.AnalogInputPorts{},
		AnalogOutput:  make(map[uint16]device.AnalogOutputChannels),
		CounterInput:  make(map[uint16]device.CounterInputChannels),
		DigitalInput:  make(map[uint16]device.DigitalInputChannels),
		DigitalOutput: make(map[uint16]device.DigitalOutputChannels),
	}
	if !p.IsSimulated {
		next.Serial = new(d.Key)
	}
	if legacyIdentifier.MatchString(p.Identifier) {
		next.Identifier = new(p.Identifier)
	}
	next.AnalogInput.Channels = make(map[uint16]channel.Key)
	for k, ch := range p.AnalogInput.Channels {
		if k == legacyTemperatureKey {
			next.AnalogInput.Temperature = optional(ch)
			continue
		}
		n, err := port(k)
		if err != nil {
			unknown = append(unknown, k)
			continue
		}
		next.AnalogInput.Channels[n] = ch
	}
	for k, pair := range p.AnalogOutput.Channels {
		n, err := port(k)
		if err != nil {
			unknown = append(unknown, k)
			continue
		}
		next.AnalogOutput[n] = device.AnalogOutputChannels{
			Command: optional(pair.Command),
			State:   optional(pair.State),
		}
	}
	for k, ch := range p.CounterInput.Channels {
		n, err := port(k)
		if err != nil {
			unknown = append(unknown, k)
			continue
		}
		next.CounterInput[n] = device.CounterInputChannels{Channel: optional(ch)}
	}
	return next, append(unknown, digitalPorts(&next, p)...)
}

// digitalPorts converts the digital lines of p onto next. Each legacy key is
// <port>l<line>. It returns the keys that it leaves out because they have another form.
func digitalPorts(next *device.Device, p legacyProperties) []string {
	var unknown []string
	for k, ch := range p.DigitalInput.Channels {
		pn, ln, err := line(k)
		if err != nil {
			unknown = append(unknown, k)
			continue
		}
		in, ok := next.DigitalInput[pn]
		if !ok {
			in = device.DigitalInputChannels{Lines: make(map[uint8]channel.Key)}
		}
		in.Lines[ln] = ch
		next.DigitalInput[pn] = in
	}
	for k, pair := range p.DigitalOutput.Channels {
		// No write reaches a line with no command channel.
		if pair.Command == 0 {
			continue
		}
		pn, ln, err := line(k)
		if err != nil {
			unknown = append(unknown, k)
			continue
		}
		out, ok := next.DigitalOutput[pn]
		if !ok {
			out = device.DigitalOutputChannels{
				Lines: make(map[uint8]channel.CommandStatePair),
			}
		}
		out.Lines[ln] = channel.CommandStatePair{
			Command: pair.Command,
			State:   optional(pair.State),
		}
		next.DigitalOutput[pn] = out
	}
	return unknown
}
