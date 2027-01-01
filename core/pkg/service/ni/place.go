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
	"encoding/json/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/validate"
)

var (
	analogInputAddress  = regexp.MustCompile(`^(?:ai)?(\d+)$`)
	analogOutputAddress = regexp.MustCompile(`^(?:ao)?(\d+)$`)
	counterAddress      = regexp.MustCompile(`^(?:ctr)?(\d+)$`)
	digitalLineAddress  = regexp.MustCompile(`^port(\d+)/line(\d+)$`)
)

// parseNumber returns the number that the first group of form finds in address.
func parseNumber(form *regexp.Regexp, address, example string) (uint16, error) {
	if m := form.FindStringSubmatch(address); m != nil {
		if n, err := strconv.ParseUint(m[1], 10, 16); err == nil {
			return uint16(n), nil
		}
	}
	return 0, addressError(address, example)
}

func addressError(address, example string) error {
	return validate.Errorf(
		"the channel cannot use %q: its port has a name such as %q", address, example,
	)
}

// placer moves the entries of the NI task configs.
type placer struct{ svc *Service }

// hardware returns what the Driver read about the ports of the device with the ID, or
// nil when no scan has reported them.
func (p placer) hardware(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (*device.Hardware, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return nil, err
	}
	var d device.Device
	if err = p.svc.Devices.NewRetrieve().
		Where(device.MatchKeys(key)).
		Entry(&d).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return d.Hardware, nil
}

// beside implements config.Placement. One DAQmx task uses the modules of one chassis.
func (p placer) beside(
	ctx context.Context,
	snap gorp.Snapshot,
	a, b resource.ID,
) (bool, error) {
	keys := make([]device.Key, 2)
	for i, id := range []resource.ID{a, b} {
		key, err := uuid.Parse(id.Key)
		if err != nil {
			return false, err
		}
		keys[i] = key
	}
	var devices []device.Device
	if err := p.svc.Devices.NewRetrieve().
		Where(device.MatchKeys(keys...)).
		Entries(&devices).
		Exec(ctx, snap); err != nil {
		return false, err
	}
	return devices[0].Chassis != nil &&
		devices[1].Chassis != nil &&
		*devices[0].Chassis == *devices[1].Chassis, nil
}

// setNumber returns the edit that changes the number held in field to number.
func setNumber[N uint8 | uint16](field string, held, number N) []patch.Set {
	if held == number {
		return nil
	}
	return []patch.Set{{Path: []string{field}, Value: number}}
}

// setDevice returns the edit that puts an entry of the device held on the device with
// the ID.
func setDevice(held *device.Key, id resource.ID) []patch.Set {
	if deviceID(held) == id {
		return nil
	}
	return []patch.Set{{Path: []string{"device"}, Value: id.Key}}
}

// heldPort is where an entry is before it moves.
type heldPort struct {
	device *device.Key
	port   uint16
}

// portKind describes the numbered ports of one kind.
type portKind struct {
	address *regexp.Regexp
	example string
	// name is the words for the ports of the kind.
	name string
}

var (
	analogInputPorts = portKind{
		address: analogInputAddress, example: "ai0", name: "analog inputs",
	}
	analogOutputPorts = portKind{
		address: analogOutputAddress, example: "ao0", name: "analog outputs",
	}
	counterPorts = portKind{
		address: counterAddress, example: "ctr0", name: "counters",
	}
)

// port is a port of a device, as one entry sees it.
type port struct {
	number uint16
	// refuses is what about the entry the port does not take, or "" when it takes it.
	refuses string
}

// checkPort returns a validation error when no port of ports has the number, or when
// that port refuses the entry.
func checkPort(kind portKind, ports []port, number uint16, address string) error {
	if len(ports) == 0 {
		return config.NoAddress("the device has no %s", kind.name)
	}
	if lo.EveryBy(ports, func(p port) bool { return p.refuses != "" }) {
		return config.NoAddress("the device does not take %s", ports[0].refuses)
	}
	p, ok := lo.Find(ports, func(p port) bool { return p.number == number })
	if !ok {
		return validate.Errorf("the device has no port %s", address)
	}
	if p.refuses != "" {
		return validate.Errorf("port %s does not take %s", address, p.refuses)
	}
	return nil
}

// numbered moves an entry that uses one numbered port. The function ports returns the
// ports of the kind, and check returns an error when no port of another device can take
// the entry.
func (p placer) numbered(
	ctx context.Context,
	snap gorp.Snapshot,
	held heldPort,
	kind portKind,
	at config.Point,
	ports func(*device.Hardware) []port,
	check func(*device.Hardware) error,
) (config.Fit, error) {
	number, err := parseNumber(kind.address, at.Address, kind.example)
	if err != nil {
		return config.Fit{}, err
	}
	moves := setDevice(held.device, at.Device)
	sets := slices.Concat(moves, setNumber("port", held.port, number))
	if len(sets) == 0 {
		return config.Fit{}, nil
	}
	hardware, err := p.hardware(ctx, snap, at.Device)
	if err != nil {
		return config.Fit{}, err
	}
	if hardware == nil {
		return config.Fit{Edits: sets}, nil
	}
	if len(moves) > 0 {
		if err = check(hardware); err != nil {
			return config.Fit{}, err
		}
	}
	if err = checkPort(kind, ports(hardware), number, at.Address); err != nil {
		return config.Fit{}, err
	}
	return config.Fit{Edits: sets}, nil
}

// tagsOf returns the fields of T that a channel has, as configs store them.
func tagsOf[T any](ch any) (T, error) {
	var tags, zero T
	b, err := json.Marshal(ch)
	if err != nil {
		return zero, err
	}
	if err = json.Unmarshal(b, &tags); err != nil {
		return zero, err
	}
	return tags, nil
}

// typeOf returns the type tag of a channel, as configs store it.
func typeOf[T ~string](ch any) (T, error) {
	tags, err := tagsOf[struct {
		Type T `json:"type"`
	}](ch)
	return tags.Type, err
}

// typeWords returns the words for the channels of a type, such as "thermocouple
// channels" for ai_thermocouple.
func typeWords[T ~string](t T) string {
	_, name, _ := strings.Cut(string(t), "_")
	return strings.NewReplacer(
		"_", " ", "iepe", "IEPE", "rtd", "RTD",
	).Replace(name) + " channels"
}

// takes returns whether a port with list takes value. An empty list says nothing.
func takes[T comparable](list []T, value T) bool {
	return len(list) == 0 || slices.Contains(list, value)
}

// refusesType returns the words for t when a port with types does not take it.
func refusesType[T ~string](types []T, t T) string {
	if takes(types, t) {
		return ""
	}
	return typeWords(t)
}

// checkRange returns an error when a device has ranges and none covers rng.
func checkRange(
	ranges []spatial.ClosedBounds,
	rng spatial.ClosedBounds,
	unit string,
) error {
	if len(ranges) == 0 ||
		slices.ContainsFunc(ranges, func(r spatial.ClosedBounds) bool {
			return r.Lower <= rng.Lower && rng.Upper <= r.Upper
		}) {
		return nil
	}
	return config.NoAddress(
		"the device has no range from %v to %v %s", rng.Lower, rng.Upper, unit,
	)
}

func noCheck(*device.Hardware) error { return nil }

func (p placer) analogRead(
	ctx context.Context,
	snap gorp.Snapshot,
	c *AnalogReadConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch AIChannel) bool {
		return ch.Variant != nil && aiField[string](ch, "Key") == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	if _, builtin := ch.Variant.(AITempBuiltinChannel); builtin {
		if at.Address != "" {
			return config.Fit{}, validate.Errorf(
				"the temperature sensor inside a device has no port",
			)
		}
		return config.Fit{Edits: setDevice(aiDevice(ch), at.Device)}, nil
	}
	// Only some types, such as voltage, have a terminal configuration.
	tags, err := tagsOf[struct {
		Type           device.AIChannelType  `json:"type"`
		TerminalConfig device.TerminalConfig `json:"terminal_config"`
	}](ch)
	if err != nil {
		return config.Fit{}, err
	}
	terminal := tags.TerminalConfig
	if terminal == device.TerminalConfigCfgDefault {
		terminal = ""
	}
	return p.numbered(ctx, snap, heldPort{
		device: aiDevice(ch), port: aiField[uint16](ch, "Port"),
	}, analogInputPorts, at, func(h *device.Hardware) []port {
		return lo.Map(h.AnalogInputs, func(p device.AnalogInputPort, _ int) port {
			refuses := refusesType(p.Types, tags.Type)
			if refuses == "" && terminal != "" && !takes(p.TerminalConfigs, terminal) {
				refuses = string(terminal) + " inputs"
			}
			return port{number: p.Port, refuses: refuses}
		})
	}, func(h *device.Hardware) error {
		switch v := ch.Variant.(type) {
		case AIVoltageChannel:
			return checkRange(h.AIVoltageRanges, v.Range, "V")
		case AICurrentChannel:
			if v.ShuntResistorLoc != ShuntResistorLocationExternal {
				return checkRange(h.AICurrentRanges, v.Range, "A")
			}
		}
		return nil
	})
}

func (p placer) analogWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	c *AnalogWriteConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch AOChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	t, err := typeOf[device.AOChannelType](ch)
	if err != nil {
		return config.Fit{}, err
	}
	return p.numbered(ctx, snap, heldPort{
		device: ch.Base().Device, port: ch.Base().Port,
	}, analogOutputPorts, at, func(h *device.Hardware) []port {
		return lo.Map(h.AnalogOutputs, func(p device.AnalogOutputPort, _ int) port {
			return port{number: p.Port, refuses: refusesType(p.Types, t)}
		})
	}, func(h *device.Hardware) error {
		switch v := ch.Variant.(type) {
		case AOVoltageChannel:
			return checkRange(h.AOVoltageRanges, v.Range, "V")
		case AOCurrentChannel:
			return checkRange(h.AOCurrentRanges, v.Range, "A")
		}
		return nil
	})
}

func (p placer) counterRead(
	ctx context.Context,
	snap gorp.Snapshot,
	c *CounterReadConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch CIChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	t, err := typeOf[device.CIChannelType](ch)
	if err != nil {
		return config.Fit{}, err
	}
	return p.numbered(ctx, snap, heldPort{
		device: ch.Base().Device, port: ch.Base().Port,
	}, counterPorts, at, func(h *device.Hardware) []port {
		return lo.Map(h.CounterInputs, func(p device.CounterPort, _ int) port {
			return port{number: p.Port, refuses: refusesType(p.Types, t)}
		})
	}, noCheck)
}

// heldLine is where a digital entry is before it moves.
type heldLine struct {
	heldPort
	line uint8
}

// digitalLine moves an entry that uses one line of a digital port. The accepts function
// returns whether a port works in the direction of the entry.
func (p placer) digitalLine(
	ctx context.Context,
	snap gorp.Snapshot,
	held heldLine,
	accepts func(device.DigitalPort) bool,
	at config.Point,
) (config.Fit, error) {
	const example = "port0/line0"
	m := digitalLineAddress.FindStringSubmatch(at.Address)
	if m == nil {
		return config.Fit{}, addressError(at.Address, example)
	}
	port, err := strconv.ParseUint(m[1], 10, 16)
	if err != nil {
		return config.Fit{}, addressError(at.Address, example)
	}
	line, err := strconv.ParseUint(m[2], 10, 8)
	if err != nil {
		return config.Fit{}, addressError(at.Address, example)
	}
	sets := slices.Concat(
		setDevice(held.device, at.Device),
		setNumber("port", held.port, uint16(port)),
		setNumber("line", held.line, uint8(line)),
	)
	if len(sets) == 0 {
		return config.Fit{}, nil
	}
	hardware, err := p.hardware(ctx, snap, at.Device)
	if err != nil {
		return config.Fit{}, err
	}
	if hardware != nil && !slices.ContainsFunc(hardware.DigitalPorts, accepts) {
		return config.Fit{}, config.NoAddress(
			"the device has no digital line for the channel",
		)
	}
	if hardware != nil && !lo.ContainsBy(
		hardware.DigitalPorts,
		func(d device.DigitalPort) bool {
			return uint64(d.Port) == port && line < uint64(d.Lines) && accepts(d)
		},
	) {
		return config.Fit{}, validate.Errorf(
			"the device has no line %s for the channel",
			at.Address,
		)
	}
	return config.Fit{Edits: sets}, nil
}

func (p placer) digitalRead(
	ctx context.Context,
	snap gorp.Snapshot,
	c *DigitalReadConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch DIChannel) bool { return ch.Key == at.Entry })
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	return p.digitalLine(ctx, snap, heldLine{
		device: ch.Device, port: ch.Port, line: ch.Line,
	}, func(d device.DigitalPort) bool { return d.Input }, at)
}

func (p placer) digitalWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	c *DigitalWriteConfig,
	at config.Point,
) (config.Fit, error) {
	ch, ok := lo.Find(c.Channels, func(ch DOChannel) bool { return ch.Key == at.Entry })
	if !ok {
		return config.Fit{}, config.EntryNotFound(at.Entry)
	}
	return p.digitalLine(ctx, snap, heldLine{
		device: ch.Device, port: ch.Port, line: ch.Line,
	}, func(d device.DigitalPort) bool { return d.Output }, at)
}
