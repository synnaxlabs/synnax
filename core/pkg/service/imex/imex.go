// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package imex defines the Envelope, the portable format for one importable or
// exportable resource. The wire shape is flat at the top level:
//
//	{"version":1,"type":"log","name":"...","channels":[...]}
//
// Version, Type, and Name are promoted to typed fields for routing and file naming; the
// rest of the body is opaque, decoded by Decode and built by Encode.
// Services register with the Service registry and are routed by Type.
package imex

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding"
	xjson "github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Version is the per-schema integer version stamped on every envelope. It decodes from
// the canonical numeric form and from the legacy "N.0.0" semver strings older Console
// exports wrote.
type Version uint64

// UnmarshalJSONFrom decodes a Version from the numeric JSON form or a legacy "N.0.0"
// semver string.
func (v *Version) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	kind := dec.PeekKind()
	if kind != '0' && kind != '"' {
		return errors.Newf("version must be a number or semver string, got %s", kind)
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if kind == '"' {
		parsed, err := legacyToNumeric(tok.String())
		if err != nil {
			return err
		}
		*v = parsed
		return nil
	}
	n, err := tok.Uint()
	if err != nil {
		return errors.Wrapf(err, "invalid version number %q", tok.String())
	}
	*v = Version(n)
	return nil
}

// NewErrTooOld reports that given is a version of typ that Importer.Lift cannot lift.
// The oldest one that it can lift is oldest. The error is path-scoped to the "version"
// field.
func NewErrTooOld(typ string, given, oldest Version) error {
	return validate.PathedError(
		errors.Wrapf(
			validate.ErrValidation,
			"%s version %d is too old for a tree (oldest: %d)",
			typ, given, oldest,
		),
		"version",
	)
}

// NewErrUnsupportedVersion reports that this Core cannot read version given of typ,
// whose highest version is supported. The error is path-scoped to the "version" field.
func NewErrUnsupportedVersion(typ string, given, supported Version) error {
	reason := "is newer than this Core supports"
	if given < supported {
		reason = "is not one that an export wrote"
	}
	return validate.PathedError(
		errors.Wrapf(
			validate.ErrValidation,
			"%s version %d %s (latest: %d)", typ, given, reason, supported,
		),
		"version",
	)
}

// Ladder lifts a body stamped at any version a type has exported to the type's current
// shape. Oracle generates one for every type that declares @go imex body.
type Ladder[T any] struct {
	// First is the oldest version Decode accepts.
	First Version
	// Latest is the version stamped on exports and the newest version Decode accepts.
	Latest Version
	// Definition is the name of the generated schema of the type (Format.Definition).
	Definition string
	// Omit holds the path of each field that stays in the Core, in the form that Encode
	// takes.
	Omit []string
	// Links are the fields of an exported body that name other records.
	Links []Link
	// Decode decodes data with opts as the type's shape at version and migrates it to
	// the current shape. It returns a path-scoped validation error for a version the
	// type never exported.
	Decode func(
		ctx context.Context,
		version Version,
		data msgpack.EncodedJSON,
		opts ...json.Options,
	) (T, error)
}

// newFieldError constructs a validation error scoped to the named wire field so API
// responses can present it as a structured field error, mirroring the path-scoping done
// by NewErrUnsupportedVersion for the "version" field.
func newFieldError(field, format string, args ...any) error {
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, format, args...),
		field,
	)
}

// Envelope is the portable format for one importable or exportable resource. The public
// fields hold the wire headers; the body is private. Import handlers discriminate on
// Version, then call Decode once; exporters call Encode.
type Envelope struct {
	// Version is the per-schema integer version stamped on every envelope.
	Version Version
	// Type is the routing key for the registered Importer or Exporter, sometimes finer
	// than Importer.Type ("http_read" vs "task"). Empty on legacy Console states, which
	// Service.Import routes through Match.
	Type string
	// Name is the resource's human-readable name. Encode requires it on export. On
	// import it may be empty until Service.Import applies the opts.Filename fallback.
	Name string

	codec encoding.Codec
	raw   []byte
	// body is the decoded body of an envelope that was unmarshaled, or nil.
	body map[string]any
	// members are the fields of the body that Encode built, in the order of the file.
	members []member
	// omitted are the top-level fields that Encode left out of members.
	omitted []member
	// encoded is the body as Freeze wrote it, or nil.
	encoded jsontext.Value
	// decodeOptions are the options that WithDecodeOptions added.
	decodeOptions []json.Options
}

// MarshalJSONTo writes the body that Freeze wrote, or else the body built by Encode. It
// returns an error when the envelope has no body, so a service that returns an empty
// Envelope from Export fails loudly instead of sending null. Indentation and escaping
// come from the encoder: the codec an export writes through owns them, not this method.
//
// The order of the fields is fixed, so one record always gives the same bytes: the
// version, type, and name, then each field in the order its struct declares it. The
// entries of a map sort by name.
func (e Envelope) MarshalJSONTo(enc *jsontext.Encoder) error {
	if e.encoded != nil {
		return enc.WriteValue(e.encoded)
	}
	if e.members == nil {
		return errors.New(
			"envelope has no body; build one with Encode before marshaling",
		)
	}
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	for _, m := range e.members {
		if err := m.marshalTo(enc); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndObject)
}

// Freeze returns e with its body written now with opts, so that a later marshal reads
// nothing that opts read. An export passes the options that write its channel links,
// which read the Core. It returns an error when e has no body or opts fail to write it.
func (e *Envelope) Freeze(opts ...json.Options) (Envelope, error) {
	encoded, err := json.Marshal(*e, opts...)
	if err != nil {
		return Envelope{}, errors.Wrap(err, "encode envelope body")
	}
	c := *e
	c.encoded = encoded
	return c, nil
}

// Add appends the top-level field name with value to the body that Encode built.
func (e *Envelope) Add(name string, value any) {
	e.members = append(e.members, member{name: name, value: value})
}

// WithDecodeOptions returns e with opts added to each decode of its body. An import
// passes the options that read its channel links. e must have been unmarshaled.
func (e *Envelope) WithDecodeOptions(opts ...json.Options) Envelope {
	c := *e
	c.decodeOptions = append(slices.Clip(c.decodeOptions), opts...)
	codecOptions := append([]json.Options{decodeOptions}, c.decodeOptions...)
	c.codec = xjson.NewCodec(codecOptions...)
	return c
}

// DecodeOptions returns the options that WithDecodeOptions added, for an importer that
// decodes part of the body in a later step of its own.
func (e *Envelope) DecodeOptions() []json.Options { return e.decodeOptions }

// decodeOptions are the JSON options every import decode uses.
var decodeOptions = jsontext.AllowInvalidUTF8(true)

// Codec decodes import files. It replaces invalid UTF-8 and lone surrogates with
// U+FFFD, since Consoles before v0.57 exported lone surrogates as escapes. It rejects a
// duplicate object name, which no exporter writes.
var Codec = xjson.NewCodec(decodeOptions)

// UnmarshalJSONFrom reads a flat JSON object, promoting the headers and retaining the
// bytes for a later Decode. A duplicate object name fails the read. Decode it through
// Codec so that invalid UTF-8 reads as U+FFFD.
func (e *Envelope) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	raw, err := dec.ReadValue()
	if err != nil {
		if _, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
			return errors.Wrapf(validate.ErrValidation, "invalid JSON: %s", err)
		}
		return err
	}
	// ReadValue aliases the decoder's buffer, which the next read reuses. Decode hands
	// these bytes back long after this call, so they must be copied.
	raw = raw.Clone()
	var m map[string]any
	if err := json.Unmarshal(raw, &m, decodeOptions); err != nil {
		return err
	}
	// A JSON null decodes to a nil map rather than an error.
	if m == nil {
		return errors.Wrap(validate.ErrValidation, "envelope must be a JSON object")
	}
	return e.unmarshal(m, raw, Codec)
}

// unmarshal promotes the {version, type, name} headers onto the receiver and stashes
// raw and codec for a later Decode. Both `type` and `name` are optional: legacy Console
// state files carry neither.
func (e *Envelope) unmarshal(m map[string]any, raw []byte, codec encoding.Codec) error {
	if v, ok := m["version"]; ok {
		ver, err := versionFromAny(v)
		if err != nil {
			return err
		}
		e.Version = ver
	}
	if v, ok := m["type"]; ok {
		s, ok := v.(string)
		if !ok {
			return newFieldError("type", "type must be a string, got %T", v)
		}
		e.Type = s
	}
	if v, ok := m["name"]; ok {
		s, ok := v.(string)
		if !ok {
			return newFieldError("name", "name must be a string, got %T", v)
		}
		e.Name = s
	}
	e.codec = codec
	e.raw = raw
	e.body = m
	return nil
}

// Decode materializes the envelope body as T using the codec bound when the envelope
// was unmarshaled. T may name only the fields it needs. A body that does not fit T is a
// validation error. Envelopes built by Encode have no codec bound and must be marshaled
// and unmarshaled before Decode.
func (e *Envelope) Decode[T any]() (T, error) {
	var t T
	if e.codec == nil {
		return t, errors.New(
			"decode envelope body: envelope has no codec bound; " +
				"Encode-side envelopes must be marshaled and unmarshaled through " +
				"one of the UnmarshalX methods before Decode",
		)
	}
	if err := e.codec.Decode(e.raw, &t); err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			err = errors.Wrapf(validate.ErrValidation, "%s", err)
		}
		var zero T
		return zero, errors.Wrap(err, "decode envelope body")
	}
	return t, nil
}

// BodyExporter is implemented by a resource whose portable body differs from its stored
// shape — an Arc, whose file carries the materialized source rather than the operation
// log that reconstructs it. Encode reduces ExportBody's return in place of the
// receiver.
type BodyExporter interface {
	// ExportBody returns the value to reduce in place of the receiver. It must be a
	// struct or a map[string]any, the same forms Encode takes.
	ExportBody() any
}

// Encode reduces data to its top-level fields and stamps them onto e as the body, after
// the Version, Type, and Name headers. data wins for `type` and `name`; both must end
// up non-empty. A top-level `key` is always dropped, since importers mint a fresh one.
// On any error e is left untouched.
//
// data may be a map[string]any, whose fields sort by name; any other value must be a
// struct. A BodyExporter is reduced through ExportBody instead of directly.
//
// omit holds the path of each field to leave out: where the record sits, such as its
// group, which an import sets anew, and each field that stays in the Core. A path joins
// the names of its fields with dots, and "*" stands for each item of a list and each
// entry of a map, as in "alerts.*.status".
func (e *Envelope) Encode[T any](data T, omit ...string) error {
	value := any(data)
	if b, ok := value.(BodyExporter); ok {
		value = b.ExportBody()
	}
	fields, err := topLevel(value)
	if err != nil {
		return errors.Wrap(err, "encode envelope")
	}
	typ, name := e.Type, e.Name
	// The headers come first, and an importer mints a fresh key.
	members := make([]member, 3, len(fields)+3)
	var left []member
	for _, f := range fields {
		switch f.name {
		case "key", "version":
			continue
		case "type":
			if typ, err = headerFrom(f); err != nil {
				return err
			}
			continue
		case "name":
			if name, err = headerFrom(f); err != nil {
				return err
			}
			continue
		}
		var omitted bool
		if f.omit, omitted = below(omit, f.name); omitted {
			left = append(left, f)
			continue
		}
		members = append(members, f)
	}
	if typ == "" {
		return newFieldError("type", "type must be a non-empty string")
	}
	if name == "" {
		return newFieldError("name", "name must be a non-empty string")
	}
	members[0] = member{name: "version", value: e.Version}
	members[1] = member{name: "type", value: typ}
	members[2] = member{name: "name", value: name}
	e.Type, e.Name, e.members, e.omitted = typ, name, members, left
	return nil
}

// headerFrom returns the value of f, a type or name field of a body.
func headerFrom(f member) (string, error) {
	s, ok := f.value.(string)
	if !ok {
		return "", newFieldError(f.name, "%s must be a string, got %T", f.name, f.value)
	}
	return s, nil
}

// versionFromAny converts a generic Go value (as produced by a decode into
// map[string]any) to a Version. Accepts a JSON number and legacy "N.0.0" semver
// strings.
func versionFromAny(v any) (Version, error) {
	switch x := v.(type) {
	case float64:
		if x < 0 || x != math.Trunc(x) {
			return 0, errors.Newf(
				"invalid version number %v: must be a non-negative integer", x,
			)
		}
		return Version(x), nil
	case string:
		n, err := legacyToNumeric(x)
		if err != nil {
			return 0, err
		}
		return n, nil
	default:
		return 0, errors.Newf("version must be a number or semver string, got %T", v)
	}
}

// legacyToNumeric converts a legacy "N.0.0" semver string to the integer version N.
// Minor and patch must both be zero — older Console exports only ever stamped the
// major.
func legacyToNumeric(s string) (Version, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return 0, errors.Newf("invalid version %q: expected N.0.0", s)
	}
	major, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return 0, errors.Wrapf(err, "invalid version major %q", parts[0])
	}
	if parts[1] != "0" || parts[2] != "0" {
		return 0, errors.Newf("invalid version %q: only N.0.0 is supported", s)
	}
	return Version(major), nil
}

// member is one top-level field of a body.
type member struct {
	name  string
	value any
	// omit holds the path of each field below value to leave out.
	omit []string
}

func (m member) marshalTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.String(m.name)); err != nil {
		return err
	}
	if len(m.omit) == 0 {
		return json.MarshalEncode(enc, m.value, json.Deterministic(true))
	}
	b, err := json.Marshal(m.value, enc.Options(), json.Deterministic(true))
	if err != nil {
		return err
	}
	return copyWithout(enc, jsontext.NewDecoder(bytes.NewReader(b)), m.omit)
}

// copyWithout copies the next value of dec to enc without the fields at omit.
func copyWithout(enc *jsontext.Encoder, dec *jsontext.Decoder, omit []string) error {
	kind := dec.PeekKind()
	if len(omit) == 0 || kind != '{' && kind != '[' {
		v, err := dec.ReadValue()
		if err != nil {
			return err
		}
		return enc.WriteValue(v)
	}
	if err := copyToken(enc, dec); err != nil {
		return err
	}
	for next := dec.PeekKind(); next != '}' && next != ']'; next = dec.PeekKind() {
		step := anyStep
		if kind == '{' {
			name, err := dec.ReadToken()
			if err != nil {
				return err
			}
			step = name.String()
		}
		rest, omitted := below(omit, step)
		if omitted {
			if err := dec.SkipValue(); err != nil {
				return err
			}
			continue
		}
		if kind == '{' {
			if err := enc.WriteToken(jsontext.String(step)); err != nil {
				return err
			}
		}
		if err := copyWithout(enc, dec, rest); err != nil {
			return err
		}
	}
	return copyToken(enc, dec)
}

func copyToken(enc *jsontext.Encoder, dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	return enc.WriteToken(tok)
}

// anyStep is the step of a path that matches each item of a list and each entry of a
// map.
const anyStep = "*"

// anySteps is the step of a path that matches any number of steps, or none.
const anySteps = "**"

// below returns the rest of each path that starts with step. omitted reports whether a
// path ends there.
func below(paths []string, step string) (rest []string, omitted bool) {
	for _, path := range paths {
		first, after, more := strings.Cut(path, ".")
		if first != step && first != anyStep {
			continue
		}
		if !more {
			return nil, true
		}
		rest = append(rest, after)
	}
	return rest, false
}

// topLevel returns the top-level fields of v, a struct or a map[string]any. The fields
// of a map sort by name. A struct gives each field with a json tag name, in the order
// it declares them. The fields of an embedded untagged struct come before its own, and
// a later field takes the place of one with the same name. An omitzero field that is
// zero is left out.
func topLevel(v any) ([]member, error) {
	if m, ok := v.(map[string]any); ok {
		fields := make([]member, 0, len(m))
		for _, name := range slices.Sorted(maps.Keys(m)) {
			fields = append(fields, member{name: name, value: m[name]})
		}
		return fields, nil
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Struct {
		return nil, errors.Newf("expected struct, got %s", rv.Kind())
	}
	return appendFields(nil, rv), nil
}

func appendFields(fields []member, rv reflect.Value) []member {
	t := rv.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.Anonymous {
			continue
		}
		if _, ok := f.Tag.Lookup("json"); ok {
			continue
		}
		fv := rv.Field(i)
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
		}
		if fv.Kind() == reflect.Struct {
			fields = appendFields(fields, fv)
		}
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields = slices.DeleteFunc(fields, func(m member) bool {
			return m.name == name
		})
		if rv.Field(i).IsZero() &&
			slices.Contains(strings.Split(options, ","), "omitzero") {
			continue
		}
		fields = append(fields, member{name: name, value: rv.Field(i).Interface()})
	}
	return fields
}

// ImportOptions carries the per-request settings for an import that arrive out-of-band
// from the envelope body: the source file's name, the parent resource, the group, and
// what the importer may do.
type ImportOptions struct {
	// Filename is the name of the file the envelope was read from, possibly carrying
	// directory segments. When the envelope body has no `name` field, the file's base
	// name — with any trailing extension stripped — becomes the envelope's name. A
	// `name` in the body always wins. Service.Import applies the fallback before the
	// envelope reaches an Importer, and a Write ignores the field.
	Filename string
	// Parent is the resource to create the imported resource under, such as the project
	// of a schematic. The registry passes it through untouched; each Importer
	// decides how the parent applies to its resource type, and whether it needs one.
	Parent resource.ID
	// Group is the group a groupable resource sits in, or nil for none. An importer
	// ignores any group the envelope carries.
	Group *group.Key
	// Directory is the Arc directory that holds a new Arc of a file of a tree, or zero
	// for the root directory. The importers of other types ignore it.
	Directory resource.ID
	// Tree reports that the envelope is a file of a tree. Each of its links holds the
	// key of a stored record, and a record of a type that both a project and the Core
	// can hold is in the project Parent, or global when Parent is zero. Without it, a
	// shared item is always global.
	Tree bool
	// Rack is the rack of a new record that needs one and whose file names none, such
	// as a secret in a file on a rack. It is zero for none.
	Rack resource.ID
	// Record is the record to update, of the type of the Importer. Nil makes a new
	// record.
	Record *resource.ID
	// RenameIfTaken gives the imported resource a free name, such as "Overview (1)",
	// when another one holds its name. Without it, a taken name fails the import. The
	// records that an import makes beside the resource always get a free name.
	RenameIfTaken bool
	// Retrievable reports whether the importer can retrieve a stored record. An import
	// reuses only such records, and those that Record links already. Nil means none: a
	// bundle import leaves it nil, so its members reuse no stored record.
	Retrievable func(resource.ID) bool
	// Allows reports whether the importer can do action to the record with id. An
	// import makes a record that the file does not hold only when Allows accepts it.
	// Nil accepts nothing.
	Allows func(action access.Action, id resource.ID) bool
	// Move takes the channel links of a v0.62 file off the index channels that the
	// upgrade removed. It is nil for a file of a later version. Service sets it, so a
	// caller leaves it nil.
	Move gorp.MoveFunc
}

// CheckTree returns a validation error unless the envelope is a file of a tree. The
// importers of access records and credentials call it, because their files name records
// that a key does not name on another Core.
func (o ImportOptions) CheckTree(t resource.Type) error {
	if o.Tree {
		return nil
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"a %s file cannot be imported by itself, only with the whole folder of an "+
			"export",
		t,
	), "type")
}

// Write persists a decoded envelope on tx, under opts.Parent and opts.Group when the
// resource type uses them, and returns the ID of the resource. It creates one, or with
// opts.Record replaces that record, and it returns query.ErrNotFound when the record
// does not exist.
type Write func(context.Context, gorp.Tx, ImportOptions) (resource.ID, error)

// Importer materializes a resource from an Envelope and persists it. The envelope's
// Type is informational only, since the registry has already routed to this handler.
type Importer interface {
	// Decode validates env and migrates it to the current shape. It reads no stored
	// data, so it needs no transaction. It returns the Write that persists the
	// resource. The registry resolves the envelope's Name before Decode, so importers
	// treat it as the resource's name rather than re-deriving one from the body.
	Decode(ctx context.Context, env Envelope) (Write, error)
	// Lift returns env, a file of any version, with the body that an export of its
	// record has today. The returned envelope is in the form that Encode leaves it in,
	// and it holds each link as the decode options of env read it. Lift reads no stored
	// data, so it returns a validation error scoped to the "version" field for a
	// version that needs some (NewErrTooOld).
	Lift(ctx context.Context, env Envelope) (Envelope, error)
	// Match reports whether the envelope body, decoded as a flat map, is this
	// importer's resource. It routes envelopes carrying no `type` header: some legacy
	// Console state files never carried one, so Service.ResolveType offers the body to
	// every registered importer's Match in sorted type order, first claim winning. The
	// markers Match tests are frozen — they describe historical file shapes. Importers
	// with no typeless legacy formats return false.
	Match(data map[string]any) bool
	// RequiresLinks reports whether a record of this type needs each of its channel
	// links, as a task does: the Write keeps a link that holds 0 as an empty slot that
	// the record reports, so an import plan offers only keep for a live channel and
	// gives detach to a raw key of no channel. A record of another type works with no
	// channel in a link, so the plan also offers drop, and gives drop to such a key.
	RequiresLinks() bool
	// Format returns the form of the files that an export writes under typ, a type that
	// this importer is registered for.
	Format(typ string) Format
}

// Exporter serializes a stored resource as an Envelope, stamping its own per-schema
// version on the returned value.
type Exporter interface {
	// Export retrieves the resource identified by id from the snapshot and serializes
	// it, stamping the exporter's per-schema Version.
	Export(ctx context.Context, snap gorp.Snapshot, id resource.ID) (Envelope, error)
	// Type returns the resource type this exporter handles.
	Type() resource.Type
}

// ImportExporter is a service that implements both Importer and Exporter under the same
// resource type and can be registered with Service.RegisterImportExporter.
type ImportExporter interface {
	Importer
	Exporter
}
