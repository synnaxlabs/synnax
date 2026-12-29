// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package write checks the writes of ICD messages that task configs hold against their
// ICDs and channels, and builds the payloads that a write task sends.
package write

import (
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// defaultDataTypes holds the data type of the command channel that a client creates for
// an unscaled field of each kind, when the binding of the field names none.
var defaultDataTypes = map[payload.Kind]telem.DataType{
	payload.KindFloat:     telem.Float64T,
	payload.KindInteger:   telem.Int64T,
	payload.KindUnsigned:  telem.Uint64T,
	payload.KindBoolean:   telem.Uint8T,
	payload.KindString:    telem.StringT,
	payload.KindTimestamp: telem.TimestampT,
	payload.KindJSON:      telem.JSONT,
	payload.KindUUID:      telem.UUIDT,
	payload.KindBytes:     telem.BytesT,
}

// encoder encodes the payloads of one message, in any format.
type encoder interface {
	Encode(dst []byte, samples [][]byte) ([]byte, error)
	Check(i int, sample []byte) error
	Ready(samples [][]byte) bool
}

// newEncoder returns the encoder of the payloads that wm sends of its message in ic.
// The encoder takes one sample for each channel binding of wm, in binding order. A
// value binding sends its value as its field. dataTypes holds the data type of each
// channel that exists. A binding to another channel takes its own data type, or else
// float64 for a scaled field and the default of its field's kind for any other.
// enumerations holds the enumerations that the fields of ic link. newEncoder returns a
// validation error when wm is not valid, ic lacks the message, wm puts no field on a
// channel, a binding does not suit its field, or the encoder refuses the bindings.
func newEncoder(
	wm icd.WriteMessage,
	ic icd.ICD,
	dataTypes map[channel.Key]telem.DataType,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (encoder, error) {
	if err := wm.Validate(); err != nil {
		return nil, err
	}
	msg, err := messageOf(wm, ic)
	if err != nil {
		return nil, err
	}
	if err = bindsChannels(wm, msg); err != nil {
		return nil, err
	}
	p, bindings, err := bind(wm, msg, dataTypes, enumerations, stop)
	if err != nil {
		return nil, err
	}
	switch v := p.Variant.(type) {
	case icd.JSONPayload:
		return built(codec.NewJSONEncoder(codec.JSONMessage{
			Name:         msg.Name,
			Payload:      v,
			Bindings:     bindings,
			Enumerations: enumerations,
		}))
	case icd.BinaryPayload:
		return built(codec.NewBinaryEncoder(
			codec.BinaryMessage{Name: msg.Name, Payload: v, Bindings: bindings},
		))
	case icd.TextPayload:
		return built(codec.NewTextEncoder(
			codec.TextMessage{Name: msg.Name, Payload: v, Bindings: bindings},
		))
	default:
		panic(errors.Newf("write: unknown payload variant %T", v))
	}
}

// check checks w, a write of a message of ic, as newEncoder builds its encoder, with
// dataTypes and enumerations as in newEncoder. It passes each error to keep, when not
// nil, at the path that Resolver.Check describes, and returns the first error that keep
// does not go on past.
func check(
	w Write,
	ic icd.ICD,
	dataTypes map[channel.Key]telem.DataType,
	enumerations map[enumeration.Key]enumeration.Enumeration,
	keep func(err error) bool,
) error {
	path := w.Path
	pass := func(at []string, err error) error {
		err = validate.PathError{Err: err, Path: slices.Concat(path, at)}
		if keep != nil && keep(err) {
			return nil
		}
		return err
	}
	if err := w.Message.Validate(); err != nil {
		if err = validate.PathedError(err, path...); keep != nil && keep(err) {
			return nil
		}
		return err
	}
	msg, ok := ic.Message(w.Message.Message)
	if !ok {
		return pass([]string{"message"}, noMessage(ic, w.Name))
	}
	if err := checkParameters(w, msg, pass); err != nil {
		return err
	}
	if err := checkDisabled(w.Message, msg, pass); err != nil {
		return err
	}
	if w.Request {
		if err := refuseChannels(w.Message, msg, pass); err != nil {
			return err
		}
	} else if err := bindsChannels(w.Message, msg); err != nil {
		if err = pass([]string{"message"}, err); err != nil {
			return err
		}
	}
	p, bindings, err := bind(w.Message, msg, dataTypes, enumerations, pass)
	if err != nil {
		return err
	}
	report := func(field icd.FieldKey, err error) error {
		if field == (icd.FieldKey{}) {
			return pass([]string{"message"}, err)
		}
		if w.Request && errors.Is(err, codec.ErrUnfilled) {
			err = unvalued(msg, field)
		}
		return pass(bindingPath(w.Message, field), err)
	}
	return checkCodec(msg.Name, p, bindings, enumerations, report)
}

// checkCodec checks the codec of the message named name, with payload p and bindings,
// and passes each error to report.
func checkCodec(
	name string,
	p icd.Payload,
	bindings []codec.Binding,
	enumerations map[enumeration.Key]enumeration.Enumeration,
	report codec.Report,
) error {
	switch v := p.Variant.(type) {
	case icd.JSONPayload:
		return codec.CheckJSON(codec.JSONMessage{
			Name:         name,
			Payload:      v,
			Bindings:     bindings,
			Enumerations: enumerations,
		}, report)
	case icd.BinaryPayload:
		return codec.CheckBinary(
			codec.BinaryMessage{Name: name, Payload: v, Bindings: bindings},
			report,
		)
	case icd.TextPayload:
		return codec.CheckText(
			codec.TextMessage{Name: name, Payload: v, Bindings: bindings},
			report,
		)
	default:
		panic(errors.Newf("write: unknown payload variant %T", v))
	}
}

// messageOf returns the message of ic that wm sends. It returns a validation error when
// ic lacks the message.
func messageOf(wm icd.WriteMessage, ic icd.ICD) (icd.Message, error) {
	msg, ok := ic.Message(wm.Message)
	if !ok {
		return icd.Message{}, noMessage(ic, "")
	}
	return msg, nil
}

// noMessage returns the error of a write of a message that ic does not have. A name
// that is not empty names the write in the error.
func noMessage(ic icd.ICD, name string) error {
	err := validate.Errorf("the ICD %s does not have the message", ic.Name)
	if name == "" {
		return err
	}
	return errors.Wrap(err, name)
}

// bindsChannels returns a validation error when wm, which sends msg, puts no field on a
// channel. A binding of an HTTP parameter does not count.
func bindsChannels(wm icd.WriteMessage, msg icd.Message) error {
	params := parametersOf(msg)
	if slices.ContainsFunc(wm.Bindings, func(b icd.WriteBinding) bool {
		_, param := params[b.Base().Field]
		return b.Type() == icd.ChannelWriteBindingType && !param
	}) {
		return nil
	}
	return unsent(msg)
}

// unvalued returns the validation error of a request of msg that leaves the field with
// key with no value and no default.
func unvalued(msg icd.Message, key icd.FieldKey) error {
	name := key.String()
	for _, f := range fieldsOf(msg.Payload) {
		if f.key == key {
			name = f.name
			break
		}
	}
	return validate.Errorf(
		"message %s: field %s needs a value or a default",
		msg.Name,
		name,
	)
}

// checkDisabled passes to report a validation error for each disabled binding of wm, a
// write of msg, whose field another binding fills.
func checkDisabled(wm icd.WriteMessage, msg icd.Message, report report) error {
	for j, b := range wm.DisabledBindings {
		key := b.Base().Field
		if !lo.ContainsBy(wm.Bindings, func(on icd.WriteBinding) bool {
			return on.Base().Field == key
		}) {
			continue
		}
		f, _ := lo.Find(msg.Payload.FieldBases(), func(f icd.BaseField) bool {
			return f.Key == key
		})
		err := report(
			[]string{"disabled_bindings", strconv.Itoa(j), "field"},
			validate.Errorf(
				"field %s is enabled and disabled at the same time",
				f.Name,
			),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// refuseChannels passes to report, at the binding, a validation error for each channel
// binding of a field of wm, a request of msg, which a read task sends with no command
// channels. checkParameters reports a channel binding of an HTTP parameter.
func refuseChannels(wm icd.WriteMessage, msg icd.Message, report report) error {
	names := lo.SliceToMap(fieldsOf(msg.Payload), func(f field) (icd.FieldKey, string) {
		return f.key, f.name
	})
	params := parametersOf(msg)
	for j, b := range wm.Bindings {
		if _, param := params[b.Base().Field]; param ||
			b.Type() != icd.ChannelWriteBindingType {
			continue
		}
		name, ok := names[b.Base().Field]
		if !ok {
			name = b.Base().Field.String()
		}
		err := report([]string{"bindings", strconv.Itoa(j)}, validate.Errorf(
			"field %s of a request takes a value, not a channel",
			name,
		))
		if err != nil {
			return err
		}
	}
	return nil
}

// bindingPath returns the path, under its message, of the binding of the field with key
// in wm: the last binding that names the field, or else the key of the field under the
// bindings, where a binding of it goes.
func bindingPath(wm icd.WriteMessage, key icd.FieldKey) []string {
	for j, b := range slices.Backward(wm.Bindings) {
		if b.Base().Field == key {
			return []string{"bindings", strconv.Itoa(j)}
		}
	}
	return []string{"bindings", key.String()}
}

// built returns e, or a nil encoder when err is not nil.
func built[E encoder](e E, err error) (encoder, error) {
	if err != nil {
		return nil, err
	}
	return e, nil
}

// report takes each error of a write message with the path, under the message, of the
// value that the user changes to fix it. It returns nil to go on past the error, or the
// error to return.
type report func(at []string, err error) error

// stop is the report of an encoder, which returns the first error at its path.
func stop(at []string, err error) error { return validate.PathedError(err, at...) }

// bind returns the payload of msg with the value of each value binding of wm as the
// default of its field, and the codec binding of each channel binding, in binding
// order. It skips each binding of an HTTP parameter of msg, which checkParameters
// checks. dataTypes and enumerations are as in newEncoder. bind passes to report the
// error of a value binding that names no field of the payload, a field that another
// binding names, or the identifier field, or that holds a value its field cannot send,
// and leaves the value out. The encoder checks the channel bindings.
func bind(
	wm icd.WriteMessage,
	msg icd.Message,
	dataTypes map[channel.Key]telem.DataType,
	enumerations map[enumeration.Key]enumeration.Enumeration,
	report report,
) (icd.Payload, []codec.Binding, error) {
	p := msg.Payload
	params := parametersOf(msg)
	fields := fieldsOf(p)
	at := make(map[icd.FieldKey]int, len(fields))
	for i, f := range fields {
		at[f.key] = i
	}
	counts := make(map[icd.FieldKey]int, len(wm.Bindings))
	for _, b := range wm.Bindings {
		counts[b.Base().Field]++
	}
	var bindings []codec.Binding
	for j, b := range wm.Bindings {
		pass := func(err error, segment string) error {
			return report([]string{"bindings", strconv.Itoa(j), segment}, err)
		}
		key := b.Base().Field
		if _, param := params[key]; param {
			continue
		}
		i, ok := at[key]
		switch v := b.Variant.(type) {
		case icd.ChannelWriteBinding:
			dt, found := dataTypes[v.Channel]
			// The encoder refuses a binding to a field that does not exist.
			if !found && ok {
				dt = lo.FromPtrOr(v.DataType, fields[i].dataType())
			}
			bindings = append(bindings, codec.Binding{Field: key, DataType: dt})
		case icd.ValueWriteBinding:
			var err error
			if !ok {
				err = validate.Errorf("field %s does not exist", key)
			} else {
				err = takesValue(fields[i], counts[key])
			}
			if err != nil {
				err = pass(err, "field")
			} else if valued, valueErr := withFieldValue(
				p, i, v.Value, enumerations,
			); valueErr != nil {
				err = pass(valueErr, "value")
			} else {
				p = valued
			}
			if err != nil {
				return icd.Payload{}, nil, err
			}
		default:
			panic(errors.Newf("write: unknown write binding variant %T", v))
		}
	}
	return p, bindings, nil
}

// takesValue returns a validation error when f, a field that count bindings name, does
// not take the value of a binding.
func takesValue(f field, count int) error {
	if count > 1 {
		return validate.Errorf("field %s has more than one binding", f.name)
	}
	if f.identifier {
		return validate.Errorf(
			"field %s holds the identifier, so it takes no value",
			f.name,
		)
	}
	return nil
}

// field is the part of a message field that a write checks.
type field struct {
	key    icd.FieldKey
	name   string
	kind   payload.Kind
	scaled bool
	// identifier is true when the field holds the identifier of its message.
	identifier bool
}

func newField(b icd.BaseField, k payload.Kind) field {
	return field{
		key:    b.Key,
		name:   b.Name,
		kind:   k,
		scaled: b.Scale != 1 || b.Offset != 0,
	}
}

// dataType returns the data type of the command channel that a client creates for f
// when its binding names none. A scaled field takes float64, because the codec writes a
// scaled field only from a float channel.
func (f field) dataType() telem.DataType {
	if f.scaled {
		return telem.Float64T
	}
	return defaultDataTypes[f.kind]
}

// unsent returns the validation error of a write of msg that puts no field on a
// channel. It says whether msg has no fields, only its identifier field, or no field
// that the write puts on a channel.
func unsent(msg icd.Message) error {
	fields := fieldsOf(msg.Payload)
	switch {
	case len(fields) == 0:
		return validate.Errorf("message %q has no fields", msg.Name)
	case !slices.ContainsFunc(fields, func(f field) bool { return !f.identifier }):
		return validate.Errorf("message %q has only its identifier field", msg.Name)
	default:
		return validate.Errorf("message %q has no field on a channel", msg.Name)
	}
}

// fieldsOf returns the fields of p, in order. A text field encodes a float.
func fieldsOf(p icd.Payload) []field {
	switch v := p.Variant.(type) {
	case icd.JSONPayload:
		return lo.Map(v.Fields, func(f icd.JSONField, _ int) field {
			return newField(f.Base().BaseField, f.Type())
		})
	case icd.BinaryPayload:
		var id *icd.FieldKey
		if v.Identifier != nil {
			if fi, ok := v.Identifier.Variant.(icd.FieldIdentifier); ok {
				id = &fi.Field
			}
		}
		return lo.Map(v.Fields, func(f icd.BinaryField, _ int) field {
			out := newField(f.Base().BaseField, payload.Kind(f.Kind()))
			out.identifier = id != nil && *id == out.key
			return out
		})
	case icd.TextPayload:
		return lo.Map(v.Fields, func(f icd.TextField, _ int) field {
			return newField(f.Base().BaseField, payload.KindFloat)
		})
	default:
		panic(errors.Newf("write: unknown payload variant %T", v))
	}
}

// withFieldValue returns p with v as the default of field i. enumerations holds the
// enumeration that the field links. It returns a validation error when v is not of the
// kind of the field, or when the field cannot send v.
func withFieldValue(
	p icd.Payload,
	i int,
	v icd.WriteValue,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (icd.Payload, error) {
	var (
		name, kind string
		ok         bool
		err        error
	)
	switch pv := p.Variant.(type) {
	case icd.JSONPayload:
		pv.Fields = slices.Clone(pv.Fields)
		f := &pv.Fields[i]
		name, kind = f.Base().Name, string(f.Type())
		if *f, ok = jsonWithValue(*f, v); ok {
			err = codec.CheckDefault(*f, enumerations)
		}
		p.Variant = pv
	case icd.BinaryPayload:
		pv.Fields = slices.Clone(pv.Fields)
		f := &pv.Fields[i]
		name, kind = f.Base().Name, string(f.Kind())
		if *f, ok = binaryWithValue(*f, v); ok {
			err = icd.CheckBinaryDefault(*f)
		}
		p.Variant = pv
	case icd.TextPayload:
		pv.Fields = slices.Clone(pv.Fields)
		f := &pv.Fields[i]
		name, kind = f.Base().Name, string(payload.KindFloat)
		if *f, ok = textWithValue(*f, v); ok {
			err = icd.CheckTextDefault(*f)
		}
		p.Variant = pv
	default:
		panic(errors.Newf("write: unknown payload variant %T", pv))
	}
	if !ok {
		return icd.Payload{}, validate.Errorf(
			"field %s of kind %s needs a value of its kind",
			name,
			kind,
		)
	}
	if err != nil {
		return icd.Payload{}, errors.Wrapf(err, "field %s", name)
	}
	return p, nil
}

// jsonWithValue returns f with v as its default, and false when v is not of the kind of
// f.
func jsonWithValue(f icd.JSONField, v icd.WriteValue) (icd.JSONField, bool) {
	switch x := v.Variant.(type) {
	case icd.FloatWriteValue:
		return withDefault(f, func(fv *icd.FloatJSONField) { fv.Default = &x.Value })
	case icd.IntegerWriteValue:
		return withDefault(f, func(fv *icd.IntegerJSONField) { fv.Default = &x.Value })
	case icd.UnsignedWriteValue:
		return withDefault(f, func(fv *icd.UnsignedJSONField) { fv.Default = &x.Value })
	case icd.StringWriteValue:
		return withDefault(f, func(fv *icd.StringJSONField) { fv.Default = &x.Value })
	case icd.BooleanWriteValue:
		return withDefault(f, func(fv *icd.BooleanJSONField) { fv.Default = &x.Value })
	case icd.TimestampWriteValue:
		return withDefault(f, func(fv *icd.TimestampJSONField) {
			fv.Default = &icd.TimestampDefault{Variant: icd.ConstantTimestampDefault(x)}
		})
	case icd.JSONWriteValue:
		return withDefault(f, func(fv *icd.JSONJSONField) { fv.Default = &x.Value })
	case icd.UUIDWriteValue:
		return withDefault(f, func(fv *icd.UUIDJSONField) {
			fv.Default = &icd.UUIDDefault{Variant: icd.ConstantUUIDDefault(x)}
		})
	case icd.BytesWriteValue:
		return withDefault(f, func(fv *icd.BytesJSONField) { fv.Default = &x.Value })
	default:
		panic(errors.Newf("write: unknown write value variant %T", x))
	}
}

// withDefault returns f with set applied to its variant, and false when f is not an F.
func withDefault[F icd.JSONFieldVariant](
	f icd.JSONField,
	set func(*F),
) (icd.JSONField, bool) {
	fv, ok := f.Variant.(F)
	if ok {
		set(&fv)
		f.Variant = fv
	}
	return f, ok
}

// binaryWithValue returns f with v as its default, and false when v is not of the kind
// of f.
func binaryWithValue(f icd.BinaryField, v icd.WriteValue) (icd.BinaryField, bool) {
	switch x := v.Variant.(type) {
	case icd.FloatWriteValue:
		fv, ok := f.Variant.(icd.FloatBinaryField)
		if ok {
			fv.Default = &x.Value
			f.Variant = fv
		}
		return f, ok
	case icd.IntegerWriteValue:
		fv, ok := f.Variant.(icd.IntegerBinaryField)
		if ok {
			fv.Default = &x.Value
			f.Variant = fv
		}
		return f, ok
	case icd.UnsignedWriteValue:
		fv, ok := f.Variant.(icd.UnsignedBinaryField)
		if ok {
			fv.Default = &x.Value
			f.Variant = fv
		}
		return f, ok
	}
	return f, false
}

// textWithValue returns f with v as its default, and false when v is not a float.
func textWithValue(f icd.TextField, v icd.WriteValue) (icd.TextField, bool) {
	x, ok := v.Variant.(icd.FloatWriteValue)
	if !ok {
		return f, false
	}
	switch fv := f.Variant.(type) {
	case icd.DelimitedTextField:
		fv.Default = &x.Value
		f.Variant = fv
	case icd.TaggedTextField:
		fv.Default = &x.Value
		f.Variant = fv
	default:
		panic(errors.Newf("write: unknown text field variant %T", fv))
	}
	return f, true
}
