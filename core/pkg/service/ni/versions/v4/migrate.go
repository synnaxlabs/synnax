// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of the NI task configs, which is the current
// format. It migrates version 3 configs to it.
package v4

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	"github.com/synnaxlabs/x/errors"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	"go.uber.org/zap"
)

// narrowPort clamps a port to [0, math.MaxUint16] and reports whether it changed.
func narrowPort(old uint32) (uint16, bool) {
	port := min(old, math.MaxUint16)
	return uint16(port), port != old
}

// MigrateBaseAIChannel lifts a v3 analog input base to v4. A port above 65535 clamps
// and disables the channel.
func MigrateBaseAIChannel(
	ctx context.Context,
	old v3.BaseAIChannel,
) (BaseAIChannel, error) {
	base, err := autoMigrateBaseAIChannel(ctx, old)
	if err != nil {
		return BaseAIChannel{}, err
	}
	var clamped bool
	base.Port, clamped = narrowPort(old.Port)
	base.Disabled = base.Disabled || clamped
	return base, nil
}

// MigrateBaseAOChannel lifts a v3 analog output base to v4. A port above 65535 clamps
// and disables the channel.
func MigrateBaseAOChannel(
	ctx context.Context,
	old v3.BaseAOChannel,
) (BaseAOChannel, error) {
	base, err := autoMigrateBaseAOChannel(ctx, old)
	if err != nil {
		return BaseAOChannel{}, err
	}
	var clamped bool
	base.Port, clamped = narrowPort(old.Port)
	base.Disabled = base.Disabled || clamped
	return base, nil
}

// MigrateBaseCIChannel lifts a v3 counter input base to v4. A port above 65535 clamps
// and disables the channel.
func MigrateBaseCIChannel(
	ctx context.Context,
	old v3.BaseCIChannel,
) (BaseCIChannel, error) {
	base, err := autoMigrateBaseCIChannel(ctx, old)
	if err != nil {
		return BaseCIChannel{}, err
	}
	var clamped bool
	base.Port, clamped = narrowPort(old.Port)
	base.Disabled = base.Disabled || clamped
	return base, nil
}

// MigrateCJC lifts a v3 cold-junction source to v4. The built_in source becomes
// builtin. A port above 65535 clamps. MigrateAnalogReadConfig disables the channel
// that holds it.
func MigrateCJC(ctx context.Context, old v3.CJC) (CJC, error) {
	switch c := old.Variant.(type) {
	case v3.BuiltInCJC:
		return CJC{Variant: BuiltinCJC{}}, nil
	case v3.ChanCJC:
		port, _ := narrowPort(c.Port)
		return CJC{Variant: ChanCJC{Port: port}}, nil
	}
	return autoMigrateCJC(ctx, old)
}

// MigrateWriteConfig lifts a v3 write config to v4. A v3 task writes each command at
// once, so its execution rate is 0.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	return autoMigrateWriteConfig(ctx, old)
}

// MigrateTerminal lifts a v3 terminal to v4. The NI device schema now defines its
// terminal configuration, with the same values.
func MigrateTerminal(ctx context.Context, old v3.Terminal) (Terminal, error) {
	return autoMigrateTerminal(ctx, old)
}

// MigrateDIChannel lifts a v3 digital input channel to v4. A port above 65535 clamps
// and disables the channel.
func MigrateDIChannel(ctx context.Context, old v3.DIChannel) (DIChannel, error) {
	ch, err := autoMigrateDIChannel(ctx, old)
	if err != nil {
		return DIChannel{}, err
	}
	var clamped bool
	ch.Port, clamped = narrowPort(old.Port)
	ch.Disabled = ch.Disabled || clamped
	return ch, nil
}

// MigrateDOChannel lifts a v3 digital output channel to v4. A port above 65535 clamps
// and disables the channel.
func MigrateDOChannel(ctx context.Context, old v3.DOChannel) (DOChannel, error) {
	ch, err := autoMigrateDOChannel(ctx, old)
	if err != nil {
		return DOChannel{}, err
	}
	var clamped bool
	ch.Port, clamped = narrowPort(old.Port)
	ch.Disabled = ch.Disabled || clamped
	return ch, nil
}

// MigrateMinMaxVal lifts a v3 minimum and maximum into a v4 range, swapping a reversed
// pair. An equal pair returns a zero range, which the config migrations replace with
// the default range of the channel type.
func MigrateMinMaxVal(ctx context.Context, old v3.MinMaxVal) (MinMaxVal, error) {
	m, err := autoMigrateMinMaxVal(ctx, old)
	if err != nil || old.MinVal == old.MaxVal {
		return m, err
	}
	m.Range = spatial.ClosedBounds{
		Lower: min(old.MinVal, old.MaxVal),
		Upper: max(old.MinVal, old.MaxVal),
	}
	return m, nil
}

// MigrateAnalogReadConfig lifts a v3 analog read config to v4. A thermocouple whose
// cold-junction port clamps is disabled.
func MigrateAnalogReadConfig(
	ctx context.Context,
	old v3.AnalogReadConfig,
) (AnalogReadConfig, error) {
	cfg, err := autoMigrateAnalogReadConfig(ctx, old)
	if err != nil {
		return AnalogReadConfig{}, err
	}
	for i, ch := range old.Channels {
		tc, ok := ch.Variant.(v3.AIThermocoupleChannel)
		if !ok {
			continue
		}
		c, ok := tc.CJC.Variant.(v3.ChanCJC)
		if !ok {
			continue
		}
		if _, clamped := narrowPort(c.Port); clamped {
			n, ok := cfg.Channels[i].Variant.(AIThermocoupleChannel)
			if !ok {
				return AnalogReadConfig{}, errVariantChanged(
					tc.Key,
					cfg.Channels[i].Variant,
				)
			}
			n.Disabled = true
			cfg.Channels[i].Variant = n
		}
	}
	for i := range cfg.Channels {
		cfg.Channels[i].Variant = defaultRange(cfg.Channels[i].Variant)
	}
	cfg.Inline = analogScales(old)
	return cfg, nil
}

// MigrateAnalogWriteConfig lifts a v3 analog write config to v4. Each channel takes
// the device of the task. A function generator frequency that is not a positive finite
// number becomes 1 Hz.
func MigrateAnalogWriteConfig(
	ctx context.Context,
	old v3.AnalogWriteConfig,
) (AnalogWriteConfig, error) {
	cfg, err := autoMigrateAnalogWriteConfig(ctx, old)
	if err != nil {
		return AnalogWriteConfig{}, err
	}
	cfg.PersistConfig = old.PersistConfig
	dev := typedKey(old.Device)
	for i := range cfg.Channels {
		ch := &cfg.Channels[i]
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		base.Device = dev
		ch.SetBase(base)
		v, ok := ch.Variant.(AOFuncGenChannel)
		if ok && (!(v.Frequency > 0) || math.IsInf(v.Frequency, 1)) {
			v.Frequency = 1
			ch.Variant = v
		}
		ch.Variant = defaultRange(ch.Variant)
	}
	cfg.Inline = outputScales(old)
	return cfg, nil
}

// MigrateCounterReadConfig lifts a v3 counter read config to v4.
func MigrateCounterReadConfig(
	ctx context.Context,
	old v3.CounterReadConfig,
) (CounterReadConfig, error) {
	cfg, err := autoMigrateCounterReadConfig(ctx, old)
	if err != nil {
		return CounterReadConfig{}, err
	}
	for i := range cfg.Channels {
		cfg.Channels[i].Variant = defaultRange(cfg.Channels[i].Variant)
	}
	cfg.Inline = counterScales(old)
	return cfg, nil
}

// MigrateAIChannel lifts a v3 analog input channel to v4. A channel that had a custom
// scale takes the units and the range of its reading, and its scale goes to the inline
// scales of the config. So does the calibration of a force, pressure, or torque bridge,
// which becomes a plain bridge.
func MigrateAIChannel(ctx context.Context, old v3.AIChannel) (AIChannel, error) {
	reading := old
	if cal, ok := calibrationOf(old.Variant); ok {
		reading.Variant = cal.bridge
	}
	ch, err := autoMigrateAIChannel(ctx, reading)
	if err != nil {
		return AIChannel{}, err
	}
	if s, ok := inputScaleOf(old.Variant); ok {
		ch.Variant = unscale(s, ch.Variant)
	}
	return ch, nil
}

// MigrateCIChannel lifts a v3 counter input channel to v4. A frequency or period
// measurement time in seconds becomes a span of at least 1 ns, and one that is not a
// positive number takes the default. A custom scale moves as in MigrateAIChannel.
func MigrateCIChannel(ctx context.Context, old v3.CIChannel) (CIChannel, error) {
	ch, err := autoMigrateCIChannel(ctx, old)
	if err != nil {
		return CIChannel{}, err
	}
	switch o := old.Variant.(type) {
	case v3.CIFrequencyChannel:
		n := as[CIFrequencyChannel](ch.Variant)
		n.MeasTime = migrateMeasTime(o.MeasTime, 6*telem.Microsecond)
		ch.Variant = n
	case v3.CIPeriodChannel:
		n := as[CIPeriodChannel](ch.Variant)
		n.MeasTime = migrateMeasTime(o.MeasTime, telem.Millisecond)
		ch.Variant = n
	}
	if s, ok := inputScaleOf(old.Variant); ok {
		ch.Variant = unscale(s, ch.Variant)
	}
	return ch, nil
}

// MigrateCommandedAOChannel lifts the command and state channels of a v3 analog output
// to v4. LiftInline of the scale service sets its scale.
func MigrateCommandedAOChannel(
	ctx context.Context,
	old v3.CommandedAOChannel,
) (CommandedAOChannel, error) {
	return autoMigrateCommandedAOChannel(ctx, old)
}

// MigrateAOChannel lifts a v3 analog output channel to v4. A channel that had a custom
// scale takes the range of its port, and its scale goes to the inline scales of the
// config.
func MigrateAOChannel(ctx context.Context, old v3.AOChannel) (AOChannel, error) {
	ch, err := autoMigrateAOChannel(ctx, old)
	if err != nil {
		return AOChannel{}, err
	}
	if s, ok := outputScaleOf(old.Variant); ok {
		ch.Variant = unscale(s, ch.Variant)
	}
	return ch, nil
}

// maxMeasTime is the largest span a JavaScript number holds exactly.
const maxMeasTime telem.TimeSpan = 1<<53 - 1

func migrateMeasTime(seconds float64, def telem.TimeSpan) telem.TimeSpan {
	if math.IsNaN(seconds) || seconds <= 0 {
		return def
	}
	ns := math.Round(seconds * float64(telem.Second))
	return telem.TimeSpan(min(max(ns, 1), float64(maxMeasTime)))
}

// MigrateDigitalReadConfig lifts a v3 digital read config to v4. Each channel takes the
// device of the task.
func MigrateDigitalReadConfig(
	ctx context.Context,
	old v3.DigitalReadConfig,
) (DigitalReadConfig, error) {
	cfg, err := autoMigrateDigitalReadConfig(ctx, old)
	if err != nil {
		return DigitalReadConfig{}, err
	}
	dev := typedKey(old.Device)
	for i := range cfg.Channels {
		cfg.Channels[i].Device = dev
	}
	return cfg, nil
}

// MigrateDigitalWriteConfig lifts a v3 digital write config to v4. Each channel takes
// the device of the task.
func MigrateDigitalWriteConfig(
	ctx context.Context,
	old v3.DigitalWriteConfig,
) (DigitalWriteConfig, error) {
	cfg, err := autoMigrateDigitalWriteConfig(ctx, old)
	if err != nil {
		return DigitalWriteConfig{}, err
	}
	cfg.PersistConfig = old.PersistConfig
	dev := typedKey(old.Device)
	for i := range cfg.Channels {
		cfg.Channels[i].Device = dev
	}
	return cfg, nil
}

// changeLog logs the fields a migration narrows in one stored channel.
type changeLog struct {
	ins     alamos.Instrumentation
	config  uuid.UUID
	channel string
}

func (l changeLog) warn(field string, before, after zap.Field) {
	l.ins.L.Warn(
		"narrowed an NI channel field",
		zap.Stringer("config", l.config),
		zap.String("channel", l.channel),
		zap.String("field", field),
		before,
		after,
	)
}

type number interface {
	~uint16 | ~uint32 | ~float64
}

// logNumber logs field when its old and new values differ. A NaN old value always
// differs.
func logNumber[O, N number](l changeLog, field string, before O, after N) {
	if float64(before) != float64(after) {
		l.warn(
			field,
			zap.Float64("old", float64(before)),
			zap.Float64("new", float64(after)),
		)
	}
}

// logDisabled logs the Disabled field when its old and new values differ.
func logDisabled(l changeLog, before, after bool) {
	if before != after {
		l.warn("Disabled", zap.Bool("old", before), zap.Bool("new", after))
	}
}

func errVariantChanged(channel string, variant any) error {
	return errors.Newf("channel %s migrated to %T", channel, variant)
}

// aiBase returns the BaseAIChannel that an analog input variant embeds, or false for a
// variant without one. Every variant but the built-in temperature channel embeds one.
func aiBase[B any](
	variant any,
) (B, bool) {
	return embedded[B](variant, "BaseAIChannel")
}

// embedded returns the struct named name that variant embeds, or false for a variant
// without one.
func embedded[B any](variant any, name string) (B, bool) {
	v := reflect.ValueOf(variant)
	if v.Kind() != reflect.Struct {
		var zero B
		return zero, false
	}
	field := v.FieldByName(name)
	if !field.IsValid() {
		var zero B
		return zero, false
	}
	return reflect.TypeAssert[B](field)
}

// logRange logs the range of a channel when the migration swaps it or gives it one that
// does not come from the old one. An all-zero pair is unset, so its default is no
// change. The range of a scaled input that its scale turns into readings is no change.
func logRange(l changeLog, old, migrated any) {
	o, ok := embedded[v3.MinMaxVal](old, "MinMaxVal")
	if !ok || (o.MinVal == 0 && o.MaxVal == 0) {
		return
	}
	if s, scaled := inputScaleOf(old); scaled && s.readings.Validate() == nil {
		return
	}
	n, ok := embedded[MinMaxVal](migrated, "MinMaxVal")
	if !ok || (o.MinVal == n.Range.Lower && o.MaxVal == n.Range.Upper) {
		return
	}
	l.warn(
		"Range",
		zap.Float64s("old", []float64{o.MinVal, o.MaxVal}),
		zap.Float64s("new", []float64{n.Range.Lower, n.Range.Upper}),
	)
}

func logAIChannel(l changeLog, old v3.AIChannel, migrated AIChannel) error {
	if o, ok := old.Variant.(v3.AITempBuiltinChannel); ok {
		n, ok := migrated.Variant.(AITempBuiltinChannel)
		if !ok {
			return errVariantChanged(o.Key, migrated.Variant)
		}
		l.channel = o.Key
		logDisabled(l, o.Disabled, n.Disabled)
		return nil
	}
	if old.Variant == nil {
		return nil
	}
	o, ok := aiBase[v3.BaseAIChannel](old.Variant)
	if !ok {
		return errors.Newf("analog input variant %T has no base", old.Variant)
	}
	n, ok := aiBase[BaseAIChannel](migrated.Variant)
	if !ok {
		return errVariantChanged(o.Key, migrated.Variant)
	}
	l.channel = o.Key
	logNumber(l, "Port", o.Port, n.Port)
	logDisabled(l, o.Disabled, n.Disabled)
	logRange(l, old.Variant, migrated.Variant)
	tc, ok := old.Variant.(v3.AIThermocoupleChannel)
	if !ok {
		return nil
	}
	oldCJC, ok := tc.CJC.Variant.(v3.ChanCJC)
	if !ok {
		return nil
	}
	newTC, ok := migrated.Variant.(AIThermocoupleChannel)
	if !ok {
		return errVariantChanged(o.Key, migrated.Variant)
	}
	newCJC, ok := newTC.CJC.Variant.(ChanCJC)
	if !ok {
		return errVariantChanged(o.Key, newTC.CJC.Variant)
	}
	logNumber(l, "CJC.Port", oldCJC.Port, newCJC.Port)
	return nil
}

func logAOChannel(l changeLog, old v3.AOChannel, migrated AOChannel) error {
	if old.Variant == nil {
		return nil
	}
	o, n := old.Base(), migrated.Base()
	l.channel = o.Key
	logNumber(l, "Port", o.Port, n.Port)
	if gen, ok := old.Variant.(v3.AOFuncGenChannel); ok {
		after, ok := migrated.Variant.(AOFuncGenChannel)
		if !ok {
			return errVariantChanged(o.Key, migrated.Variant)
		}
		logNumber(l, "Frequency", gen.Frequency, after.Frequency)
	}
	logDisabled(l, o.Disabled, n.Disabled)
	logRange(l, old.Variant, migrated.Variant)
	return nil
}

func logCIChannel(l changeLog, old v3.CIChannel, migrated CIChannel) error {
	if old.Variant == nil {
		return nil
	}
	o, n := old.Base(), migrated.Base()
	l.channel = o.Key
	logNumber(l, "Port", o.Port, n.Port)
	logDisabled(l, o.Disabled, n.Disabled)
	logRange(l, old.Variant, migrated.Variant)
	return nil
}

func logDIChannel(l changeLog, old v3.DIChannel, migrated DIChannel) error {
	l.channel = old.Key
	logNumber(l, "Port", old.Port, migrated.Port)
	logDisabled(l, old.Disabled, migrated.Disabled)
	return nil
}

func logDOChannel(l changeLog, old v3.DOChannel, migrated DOChannel) error {
	l.channel = old.Key
	logNumber(l, "Port", old.Port, migrated.Port)
	logDisabled(l, old.Disabled, migrated.Disabled)
	return nil
}

// logChannels logs each channel of a config with logFn.
func logChannels[O, N any](
	l changeLog,
	old []O,
	migrated []N,
	logFn func(changeLog, O, N) error,
) error {
	for i, ch := range old {
		if err := logFn(l, ch, migrated[i]); err != nil {
			return err
		}
	}
	return nil
}

func logAnalogRead(
	l changeLog,
	old v3.AnalogReadConfig,
	migrated AnalogReadConfig,
) error {
	return logChannels(l, old.Channels, migrated.Channels, logAIChannel)
}

func logAnalogWrite(
	l changeLog,
	old v3.AnalogWriteConfig,
	migrated AnalogWriteConfig,
) error {
	return logChannels(l, old.Channels, migrated.Channels, logAOChannel)
}

func logCounterRead(
	l changeLog,
	old v3.CounterReadConfig,
	migrated CounterReadConfig,
) error {
	return logChannels(l, old.Channels, migrated.Channels, logCIChannel)
}

func logDigitalRead(
	l changeLog,
	old v3.DigitalReadConfig,
	migrated DigitalReadConfig,
) error {
	return logChannels(l, old.Channels, migrated.Channels, logDIChannel)
}

func logDigitalWrite(
	l changeLog,
	old v3.DigitalWriteConfig,
	migrated DigitalWriteConfig,
) error {
	return logChannels(l, old.Channels, migrated.Channels, logDOChannel)
}

// logged wraps a config migration so that it logs each channel field it changes.
func logged[O, N gorp.Entry[uuid.UUID]](
	migrateFn func(context.Context, O) (N, error),
	logFn func(changeLog, O, N) error,
) func(context.Context, O, alamos.Instrumentation) (N, error) {
	return func(ctx context.Context, old O, ins alamos.Instrumentation) (N, error) {
		migrated, err := migrateFn(ctx, old)
		if err != nil {
			var zero N
			return zero, err
		}
		l := changeLog{ins: ins, config: old.GorpKey()}
		if err = logFn(l, old, migrated); err != nil {
			var zero N
			return zero, err
		}
		return migrated, nil
	}
}

const migrationKey = "v62_ni_task_v4"

// AnalogReadMigration lifts stored analog read configs to v4.
var AnalogReadMigration = migrate.NewInstrumentedEntry(
	migrationKey,
	logged(MigrateAnalogReadConfig, logAnalogRead),
)

// AnalogWriteMigration lifts stored analog write configs to v4.
var AnalogWriteMigration = migrate.NewInstrumentedEntry(
	migrationKey,
	logged(MigrateAnalogWriteConfig, logAnalogWrite),
)

// CounterReadMigration lifts stored counter read configs to v4.
var CounterReadMigration = migrate.NewInstrumentedEntry(
	migrationKey,
	logged(MigrateCounterReadConfig, logCounterRead),
)

// DigitalReadMigration lifts stored digital read configs to v4.
var DigitalReadMigration = migrate.NewInstrumentedEntry(
	migrationKey,
	logged(MigrateDigitalReadConfig, logDigitalRead),
)

// DigitalWriteMigration lifts stored digital write configs to v4.
var DigitalWriteMigration = migrate.NewInstrumentedEntry(
	migrationKey,
	logged(MigrateDigitalWriteConfig, logDigitalWrite),
)

// defaultRange returns variant with a zero range replaced by the default range of its
// type. A variant without a range returns unchanged.
func defaultRange[V any](variant V) V {
	val := reflect.ValueOf(variant)
	if !val.IsValid() {
		return variant
	}
	ptr := reflect.New(val.Type())
	ptr.Elem().Set(val)
	r, ok := embeddedRange(ptr)
	if !ok || r.Range != (spatial.ClosedBounds{}) {
		return variant
	}
	def := reflect.New(val.Type())
	as[interface{ SetDefaults() }](def.Interface()).SetDefaults()
	d, _ := embeddedRange(def)
	r.Range = d.Range
	return as[V](ptr.Elem().Interface())
}

// embeddedRange returns the MinMaxVal that the struct ptr points to embeds, or false
// for a struct without one.
func embeddedRange(ptr reflect.Value) (*MinMaxVal, bool) {
	field := ptr.Elem().FieldByName("MinMaxVal")
	if !field.IsValid() || field.Type() != reflect.TypeFor[MinMaxVal]() {
		return nil, false
	}
	return as[*MinMaxVal](field.Addr().Interface()), true
}

// as returns v as a T. It panics when v is not a T, which reflection on a variant of
// a known type rules out.
func as[T any](v any) T {
	t, ok := v.(T)
	if !ok {
		panic(fmt.Sprintf("%T is not a %T", v, t))
	}
	return t
}
