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
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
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

// NewErrUnsupportedVersion reports that given exceeds the highest version this Core
// supports for typ. The error is path-scoped to the "version" field.
func NewErrUnsupportedVersion(typ string, given, supported Version) error {
	return validate.PathedError(
		errors.Wrapf(
			validate.ErrValidation,
			"%s version %d is newer than this Core supports (latest: %d)",
			typ, given, supported,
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
	body  map[string]any
	// encoded is the body as Freeze wrote it, or nil.
	encoded jsontext.Value
	// decodeOptions are the options that WithDecodeOptions added.
	decodeOptions []json.Options
}

// MarshalJSONTo writes the body that Freeze wrote, or else the body built by Encode. It
// returns an error when the envelope has no body, so a service that returns an empty
// Envelope from Export fails loudly instead of sending null. Indentation and escaping
// come from the encoder: the codec an export writes through owns them, not this method.
// Member order comes from Freeze when it wrote the body, and from the encoder if not.
func (e Envelope) MarshalJSONTo(enc *jsontext.Encoder) error {
	if e.encoded != nil {
		return enc.WriteValue(e.encoded)
	}
	if e.body == nil {
		return errors.New(
			"envelope has no body; build one with Encode before marshaling",
		)
	}
	return json.MarshalEncode(enc, e.body)
}

// Freeze returns e with its body written now with opts, in a deterministic order, so
// that a later marshal reads nothing that opts read. An export passes the options that
// write its channel links, which read the Core. It returns an error when e has no body
// or opts fail to write it.
func (e *Envelope) Freeze(opts ...json.Options) (Envelope, error) {
	if e.body == nil {
		return Envelope{}, errors.New(
			"envelope has no body; build one with Encode before freezing",
		)
	}
	encoded, err := json.Marshal(
		e.body,
		append([]json.Options{json.Deterministic(true)}, opts...)...,
	)
	if err != nil {
		return Envelope{}, errors.Wrap(err, "encode envelope body")
	}
	c := *e
	c.encoded = encoded
	return c, nil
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
// was unmarshaled. T may name only the fields it needs. Envelopes built by Encode have
// no codec bound and must be marshaled and unmarshaled before Decode.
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

// Encode reduces data to a flat map and stamps it onto e as the body, merging in the
// Version, Type, and Name headers. data wins for `type` and `name`; both must end up
// non-empty. A top-level `key` or `handle` is always dropped: an import makes new ones.
// On any error e is left untouched.
//
// data may be a map[string]any, which is merged flat; any other value must be a struct.
// A BodyExporter is reduced through ExportBody instead of directly. references names
// the top-level fields that hold where the record sits, such as its group. Encode
// leaves them out, since an import places the record anew.
func (e *Envelope) Encode[T any](data T, references ...string) error {
	value := any(data)
	if b, ok := value.(BodyExporter); ok {
		value = b.ExportBody()
	}
	// The map branch exists only for the task exporter, whose config is an opaque
	// object it merges flat rather than a Go struct. Once task configs are strongly
	// typed, this assertion (and its test) can go: every caller passes a struct.
	body, ok := value.(map[string]any)
	if !ok {
		var err error
		if body, err = structToMap(value); err != nil {
			return errors.Wrap(err, "encode envelope")
		}
	}
	for _, ref := range references {
		delete(body, ref)
	}
	// Importers mint a fresh key, so a key on the wire is noise at best and a collision
	// hazard at worst.
	delete(body, "key")
	// The record that the file came from can still hold its handle.
	delete(body, "handle")
	typ := e.Type
	if v, ok := body["type"]; ok {
		s, ok := v.(string)
		if !ok {
			return newFieldError("type", "type must be a string, got %T", v)
		}
		typ = s
	}
	if typ == "" {
		return newFieldError("type", "type must be a non-empty string")
	}
	name := e.Name
	if v, ok := body["name"]; ok {
		s, ok := v.(string)
		if !ok {
			return newFieldError("name", "name must be a string, got %T", v)
		}
		name = s
	}
	if name == "" {
		return newFieldError("name", "name must be a non-empty string")
	}
	body["version"] = e.Version
	body["type"] = typ
	body["name"] = name
	e.Type = typ
	e.Name = name
	e.body = body
	return nil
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

// structToMap reduces a struct to a flat map keyed by each field's json tag name.
// Untagged fields and `json:"-"` are skipped; embedded untagged structs are flattened,
// shallower fields winning, with same-depth collisions resolved last-wins rather than
// dropped as encoding/json would.
func structToMap(v any) (map[string]any, error) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Struct {
		return nil, errors.Newf("expected struct, got %s", rv.Kind())
	}
	m := make(map[string]any)
	flattenStruct(rv, m)
	return m, nil
}

func flattenStruct(rv reflect.Value, m map[string]any) {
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
			flattenStruct(fv, m)
		}
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag, ok := f.Tag.Lookup("json")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" || name == "-" {
			continue
		}
		m[name] = rv.Field(i).Interface()
	}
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
	// RenameIfTaken gives the imported resource a free name, such as "Overview (1)",
	// when another one holds its name. Without it, a taken name fails the import. The
	// records that an import makes beside the resource always get a free name.
	RenameIfTaken bool
	// Retrievable reports whether the importer can retrieve a stored record. An import
	// reuses only such records. Nil means none: a bundle import leaves it nil, so its
	// members reuse no stored record.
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

// Write persists a decoded envelope on tx, under opts.Parent and opts.Group when the
// resource type uses them, and returns the ID of the created resource.
type Write func(context.Context, gorp.Tx, ImportOptions) (resource.ID, error)

// Importer materializes a resource from an Envelope and persists it. The envelope's
// Type is informational only, since the registry has already routed to this handler.
type Importer interface {
	// Decode validates env and migrates it to the current shape. It reads no stored
	// data, so it needs no transaction. It returns the Write that persists the
	// resource. The registry resolves the envelope's Name before Decode, so importers
	// treat it as the resource's name rather than re-deriving one from the body.
	Decode(ctx context.Context, env Envelope) (Write, error)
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
