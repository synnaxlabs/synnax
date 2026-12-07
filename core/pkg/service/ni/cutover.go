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
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
	"strconv"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyMigration moves each NI device of the legacy device table into the chassis or
// device table, by its is_chassis property, under legacy.TypedKey of its key. Each
// moved device keeps its status. A device whose properties do not decode or whose typed
// row is invalid is quarantined. Every NI device leaves the legacy table.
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
			}
			return c.run(ctx, devices)
		},
	)
}

// legacyIdentifier is a frozen copy of the pattern that a 0.62 Core accepts for the
// identifier of an NI device.
var legacyIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{1,11}$`)

// legacyTemperatureKey is the analog input channel key of the built-in temperature
// sensor in the properties of a legacy NI device.
const legacyTemperatureKey = "boardTempSensor"

type legacyIndexed struct {
	Index    channel.Key            `json:"index"`
	Channels map[string]channel.Key `json:"channels"`
}

type legacyPair struct {
	Command channel.Key `json:"command"`
	State   channel.Key `json:"state"`
}

type legacyPairs struct {
	StateIndex channel.Key           `json:"stateIndex"`
	Channels   map[string]legacyPair `json:"channels"`
}

// legacyProperties is a frozen copy of the properties of an NI device in the legacy
// device table, as the Driver and the Console of a 0.59 to 0.62 Core write them.
type legacyProperties struct {
	IsSimulated   bool          `json:"is_simulated"`
	IsChassis     bool          `json:"is_chassis"`
	ResourceName  string        `json:"resource_name"`
	Identifier    string        `json:"identifier"`
	AnalogInput   legacyIndexed `json:"analogInput"`
	AnalogOutput  legacyPairs   `json:"analogOutput"`
	CounterInput  legacyIndexed `json:"counterInput"`
	DigitalInput  legacyIndexed `json:"digitalInput"`
	DigitalOutput legacyPairs   `json:"digitalOutput"`
	// Hardware is what a 0.62 Driver read from DAQmx about the device.
	Hardware jsontext.Value `json:"hardware"`
}

type cutover struct {
	tx       gorp.Tx
	ins      alamos.Instrumentation
	svc      *Service
	statuses *status.Service
	chassis  map[legacy.Key]chassis.Key
}

func (c cutover) run(ctx context.Context, devices *legacy.Service) error {
	var rows []legacy.Device
	if err := devices.NewRetrieve().
		Where(legacy.Match(func(_ gorp.Context, _ legacy.Retrieve, d *legacy.Device) (
			bool,
			error,
		) {
			return strings.EqualFold(d.Make, "NI"), nil
		})).
		Entries(&rows).
		Exec(ctx, c.tx); err != nil || len(rows) == 0 {
		return err
	}
	props := make([]legacyProperties, len(rows))
	decoded := make([]bool, len(rows))
	for i, d := range rows {
		var err error
		if props[i], err = decode(d.Properties); err != nil {
			if err = legacy.Quarantine(ctx, c.tx, c.ins, d, err.Error()); err != nil {
				return err
			}
			continue
		}
		decoded[i] = true
	}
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
	w := devices.NewWriter(c.tx)
	for _, d := range rows {
		if err := w.Delete(ctx, d.Key); err != nil {
			return err
		}
	}
	return nil
}

func decode(raw map[string]any) (legacyProperties, error) {
	var p legacyProperties
	b, err := json.Marshal(raw)
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return legacyProperties{}, errors.Wrap(err, "properties do not decode")
	}
	return p, nil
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
		return legacy.Quarantine(ctx, c.tx, c.ins, d, err.Error())
	}
	// Simulated hardware matches by resource name only on its own rack.
	match := chassis.MatchSerials(next.Serial)
	if next.Serial == "" {
		match = chassis.And(
			chassis.MatchResourceNames(next.ResourceName),
			chassis.MatchRacks(next.Rack),
			chassis.MatchSerials(""),
		)
	}
	var found []chassis.Chassis
	if err := c.svc.Chassis.NewRetrieve().
		Where(match).
		Entries(&found).
		Exec(ctx, c.tx); err != nil {
		return err
	}
	w := c.svc.Chassis.NewWriter(c.tx)
	var modules []device.Device
	if len(found) > 0 {
		found[0].Name = next.Name
		next = found[0]
		var err error
		if modules, err = c.detachModules(ctx, next.Key); err != nil {
			return err
		}
		if err = w.Delete(ctx, next.Key); err != nil {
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
	if err = w.Create(ctx, &next); err != nil {
		return err
	}
	if err = c.setChassis(ctx, modules, &next.Key); err != nil {
		return err
	}
	c.chassis[d.Key] = next.Key
	return c.finish(
		ctx,
		d,
		next.ResourceID(),
		legacy.CarryStatus[chassis.StatusDetails],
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
	next, err := typedDevice(d, p)
	if err != nil {
		return legacy.Quarantine(ctx, c.tx, c.ins, d, err.Error())
	}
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
	if err = next.Validate(); err != nil {
		return legacy.Quarantine(ctx, c.tx, c.ins, d, err.Error())
	}
	var found []device.Device
	if err = c.svc.Devices.NewRetrieve().
		Where(sameHardware(next)).
		Entries(&found).
		Exec(ctx, c.tx); err != nil {
		return err
	}
	w := c.svc.Devices.NewWriter(c.tx)
	if len(found) > 0 {
		if found[0].Hardware != nil {
			next.Hardware = found[0].Hardware
		}
		if found[0].Alias != "" {
			next.Alias = found[0].Alias
		}
		if err = w.Delete(ctx, found[0].Key); err != nil {
			return err
		}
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
	if err = w.Create(ctx, &next); err != nil {
		return err
	}
	return c.finish(
		ctx,
		d,
		next.ResourceID(),
		legacy.CarryStatus[device.StatusDetails],
	)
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

func (c cutover) finish(
	ctx context.Context,
	d legacy.Device,
	id resource.ID,
	carry func(
		context.Context,
		gorp.Tx,
		*status.Service,
		legacy.Key,
		resource.ID,
	) error,
) error {
	return carry(ctx, c.tx, c.statuses, d.Key, id)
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
		return 0, errors.Wrapf(validate.ErrValidation, "port %q is not a number", key)
	}
	return uint16(n), nil
}

func line(key string) (uint16, uint8, error) {
	p, l, ok := strings.Cut(key, "l")
	if !ok {
		return 0, 0, errors.Wrapf(validate.ErrValidation, "line %q has no port", key)
	}
	pn, err := port(p)
	if err != nil {
		return 0, 0, err
	}
	ln, err := strconv.ParseUint(l, 10, 8)
	if err != nil {
		return 0, 0, errors.Wrapf(
			validate.ErrValidation,
			"line %q is not a number",
			key,
		)
	}
	return pn, uint8(ln), nil
}

// typedDevice converts the legacy device d with properties p into an NI device with no
// key. An identifier that a 0.62 Core would refuse is cleared.
func typedDevice(d legacy.Device, p legacyProperties) (device.Device, error) {
	next := device.Device{
		Rack:          d.Rack,
		Name:          d.Name,
		ResourceName:  p.ResourceName,
		Alias:         d.Location,
		Model:         d.Model,
		AnalogInput:   device.AnalogInputPorts{Index: optional(p.AnalogInput.Index)},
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
			return device.Device{}, err
		}
		next.AnalogInput.Channels[n] = ch
	}
	for k, pair := range p.AnalogOutput.Channels {
		n, err := port(k)
		if err != nil {
			return device.Device{}, err
		}
		next.AnalogOutput[n] = device.AnalogOutputChannels{
			StateIndex: optional(p.AnalogOutput.StateIndex),
			Command:    optional(pair.Command),
			State:      optional(pair.State),
		}
	}
	for k, ch := range p.CounterInput.Channels {
		n, err := port(k)
		if err != nil {
			return device.Device{}, err
		}
		next.CounterInput[n] = device.CounterInputChannels{
			Index:   optional(p.CounterInput.Index),
			Channel: optional(ch),
		}
	}
	if err := digitalPorts(&next, p); err != nil {
		return device.Device{}, err
	}
	return next, nil
}

// digitalPorts converts the digital lines of p onto next. Each legacy key is
// <port>l<line>.
func digitalPorts(next *device.Device, p legacyProperties) error {
	for k, ch := range p.DigitalInput.Channels {
		pn, ln, err := line(k)
		if err != nil {
			return err
		}
		in, ok := next.DigitalInput[pn]
		if !ok {
			in = device.DigitalInputChannels{
				Index: optional(p.DigitalInput.Index),
				Lines: make(map[uint8]channel.Key),
			}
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
			return err
		}
		out, ok := next.DigitalOutput[pn]
		if !ok {
			out = device.DigitalOutputChannels{
				StateIndex: optional(p.DigitalOutput.StateIndex),
				Lines:      make(map[uint8]channel.CommandStatePair),
			}
		}
		out.Lines[ln] = channel.CommandStatePair{
			Command: pair.Command,
			State:   optional(pair.State),
		}
		next.DigitalOutput[pn] = out
	}
	return nil
}
