// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes LabJack devices in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Device]
	named      group.NamedTable[Key, *Device]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// actions it broadcasts, so the client that sent them recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a device whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

func (w Writer) setStatus(ctx context.Context, d Device) error {
	var s Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](d.ResourceID())).
		Entry(&s).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		s = status.Pending(d.ResourceID(), StatusDetails{Device: d.Key})
	} else if err != nil {
		return err
	}
	s.Name = d.Name
	s.Details.Rack = d.Rack
	return w.status.Set(ctx, &s)
}

// firstMux80Port is the lowest analog input port that a Mux80 adds to a T7.
const firstMux80Port = 48

// keys returns the port names of m in port order.
func keys[K ~string, V any](m map[K]V) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, string(k))
	}
	slices.SortFunc(names, ComparePorts)
	return names
}

// ComparePorts orders two port names by their letters, then by their number, so that
// AIN2 comes before AIN10.
func ComparePorts(a, b string) int {
	aPrefix, aNumber := splitPort(a)
	bPrefix, bNumber := splitPort(b)
	if c := strings.Compare(aPrefix, bPrefix); c != 0 {
		return c
	}
	return cmp.Compare(aNumber, bNumber)
}

// splitPort splits a port name into its letters and its number, or -1 when it has
// none.
func splitPort(port string) (string, int) {
	i := strings.LastIndexFunc(
		port,
		func(r rune) bool { return r < '0' || r > '9' },
	) + 1
	n, err := strconv.Atoi(port[i:])
	if err != nil {
		return port, -1
	}
	return port[:i], n
}

// PortChannel is a channel that a port of a device writes into: the channel of an
// input, or the state channel of an output.
type PortChannel struct {
	// Field is the path of the map that holds the port, such as ports.analog_input.
	Field string
	// Port is the name of the port.
	Port string
	// Channel is the key of the channel.
	Channel channel.Key
	// Drop removes the channel from the port: an input leaves the device, and an output
	// keeps its command.
	Drop func()
}

// PortChannels returns the channels that the ports of p write into, the inputs first,
// each map in port order. It skips an output with no state channel.
func PortChannels(p PortsVariant) []PortChannel {
	switch p := p.(type) {
	case T4Ports:
		return slices.Concat(
			inputChannels("ports.analog_input", p.AnalogInput),
			inputChannels("ports.digital_input", p.DigitalInput),
			stateChannels("ports.analog_output", p.AnalogOutput),
			stateChannels("ports.digital_output", p.DigitalOutput),
		)
	case T7Ports:
		return slices.Concat(
			inputChannels("ports.analog_input", p.AnalogInput),
			inputChannels("ports.digital_input", p.DigitalInput),
			stateChannels("ports.analog_output", p.AnalogOutput),
			stateChannels("ports.digital_output", p.DigitalOutput),
		)
	case T8Ports:
		return slices.Concat(
			inputChannels("ports.analog_input", p.AnalogInput),
			inputChannels("ports.digital_input", p.DigitalInput),
			stateChannels("ports.analog_output", p.AnalogOutput),
			stateChannels("ports.digital_output", p.DigitalOutput),
		)
	}
	return nil
}

func inputChannels[P ~string](field string, m map[P]channel.Key) []PortChannel {
	out := make([]PortChannel, 0, len(m))
	for _, port := range keys(m) {
		out = append(out, PortChannel{
			Field:   field,
			Port:    port,
			Channel: m[P(port)],
			Drop:    func() { delete(m, P(port)) },
		})
	}
	return out
}

func stateChannels[P ~string](
	field string,
	m map[P]channel.CommandStatePair,
) []PortChannel {
	out := make([]PortChannel, 0, len(m))
	for _, port := range keys(m) {
		if m[P(port)].State == nil {
			continue
		}
		out = append(out, PortChannel{
			Field:   field,
			Port:    port,
			Channel: *m[P(port)].State,
			Drop: func() {
				pair := m[P(port)]
				pair.State = nil
				m[P(port)] = pair
			},
		})
	}
	return out
}

// refuseRepeatedChannels rejects a channel that two ports write into. A command channel
// may serve several outputs, since no port writes into it.
func refuseRepeatedChannels(v *validate.Validator, p PortsVariant) {
	holders := make(map[channel.Key]string)
	for _, pc := range PortChannels(p) {
		if pc.Channel == 0 {
			continue
		}
		if first, ok := holders[pc.Channel]; ok {
			v.Ternaryf(pc.Field, true, "%s holds the channel of %s", pc.Port, first)
			continue
		}
		holders[pc.Channel] = pc.Port
	}
}

// refuseSharedPins rejects a digital port that is both an input and an output, and on a
// T4 an analog input whose pin is also mapped as a digital port. The T4's AIN4 to
// AIN11 are the pins of DIO4 to DIO11.
func refuseSharedPins(v *validate.Validator, analog, input, output []string) {
	for _, port := range output {
		v.Ternaryf(
			"ports.digital_output",
			slices.Contains(input, port),
			"%s is also a digital input",
			port,
		)
	}
	for _, port := range analog {
		dio := "DIO" + strings.TrimPrefix(port, "AIN")
		v.Ternaryf(
			"ports.analog_input",
			slices.Contains(input, dio) || slices.Contains(output, dio),
			"%s shares its pin with %s",
			port,
			dio,
		)
	}
}

// mux80AddressLines are the T7 pins that address an attached Mux80.
var mux80AddressLines = []T7DigitalPort{
	T7DigitalPortDio20,
	T7DigitalPortDio21,
	T7DigitalPortDio22,
}

// refuseMux80AddressLines rejects a digital port of p that addresses its Mux80.
func refuseMux80AddressLines(v *validate.Validator, p T7Ports) {
	for _, port := range mux80AddressLines {
		_, in := p.DigitalInput[port]
		_, out := p.DigitalOutput[port]
		v.Ternaryf(
			"ports.digital_input",
			in,
			"%s addresses the attached Mux80",
			port,
		)
		v.Ternaryf(
			"ports.digital_output",
			out,
			"%s addresses the attached Mux80",
			port,
		)
	}
}

// validateDevice rejects an invalid device, one whose ports are for another model, one
// whose ports write into one channel twice, one that gives a pin two roles, a T7 that
// maps a Mux80 port while no Mux80 is attached, and a T7 that maps a Mux80 address line
// while one is attached.
func validateDevice(d Device) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if err := d.ValidatePorts(); err != nil {
		return err
	}
	v := validate.New()
	refuseRepeatedChannels(v, d.Ports.Variant)
	switch p := d.Ports.Variant.(type) {
	case T4Ports:
		refuseSharedPins(
			v,
			keys(p.AnalogInput),
			keys(p.DigitalInput),
			keys(p.DigitalOutput),
		)
	case T7Ports:
		refuseSharedPins(v, nil, keys(p.DigitalInput), keys(p.DigitalOutput))
		if p.Mux80Attached {
			refuseMux80AddressLines(v, p)
			break
		}
		for _, port := range slices.Sorted(maps.Keys(p.AnalogInput)) {
			n, err := strconv.Atoi(strings.TrimPrefix(string(port), "AIN"))
			v.Ternaryf(
				"ports.analog_input",
				err == nil && n >= firstMux80Port,
				"%s needs mux80_attached",
				port,
			)
		}
	case T8Ports:
		refuseSharedPins(v, nil, keys(p.DigitalInput), keys(p.DigitalOutput))
	}
	return v.Error()
}

// Create stores d and writes a pending status when it has none. An existing status
// takes the name and rack of d. A device with a nil key gets a new one. It returns a
// validation error when d is invalid, its key exists, its name is taken, its ports are
// for another model, it gives a pin two roles, it maps a Mux80 port or address line
// against the Mux80 state, or its rack does not exist. After the transaction commits,
// Create broadcasts a create action that carries the stored device.
func (w Writer) Create(ctx context.Context, d *Device) error {
	if err := validateDevice(*d); err != nil {
		return err
	}
	if d.Key == uuid.Nil() {
		d.Key = uuid.New()
	}
	if err := w.checkGroup(ctx, *d); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, d); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *d); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, d.Key, NewCreateAction(CreatePayload{Device: *d}))
	return nil
}

// update applies change to the device stored under key and stores the result. A rename
// or rack move updates the status, or writes a pending one when it is missing.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Device) (Device, error),
) error {
	var prev, next Device
	var left bool
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Device](key)).
		ChangeErr(func(_ gorp.Context, d *Device) (*Device, error) {
			prev = *d
			updated, err := change(*d)
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				d.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				d.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			if err := refuseModelChange(d.Model, updated.Model); err != nil {
				return nil, err
			}
			updated.Key = key
			if err := validateDevice(updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		return w.setStatus(ctx, next)
	}
	return nil
}

func refuseModelChange(stored, next Model) error {
	v := validate.New()
	v.Ternaryf("model", next != stored, "cannot change from %s to %s", stored, next)
	return v.Error()
}

// replace stores d, read from a file, over the device that id names, and fills d with
// the stored device. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, d *Device) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(Device) (Device, error) {
		return *d, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Device](key)), d).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Device: *d}))
	return nil
}

// Delete removes the devices stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Device](keys...)).
		Exec(ctx, w.tx)
}

// leaveGroup broadcasts that the record with key left its group. It carries no
// dispatch key, so the client that moved the record applies it too.
func (w Writer) leaveGroup(key Key) {
	w.dispatcher.WithDispatchKey("").Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"group"}}),
	)
}

func (w Writer) checkGroup(ctx context.Context, d Device) error {
	return group.CheckMember(
		ctx,
		w.tx,
		d.Group,
		resource.TypeLabjackDevice,
		new(d.Rack.ResourceID()),
	)
}
