// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filename"
	"github.com/synnaxlabs/x/validate"
)

// firstVersions holds the version of each file type in the first tree that an export
// wrote. A type that is not here was at version 0. A new version of a type never
// changes its entry.
var firstVersions = map[string]imex.Version{
	"arc":                 5,
	"arc-automation":      5,
	"arc-module":          5,
	"certificate":         1,
	"channel":             3,
	"color":               1,
	"enumeration":         1,
	"ethercat_read":       4,
	"ethercat_write":      4,
	"http_read":           5,
	"http_write":          5,
	"icd":                 1,
	"kafka_read":          1,
	"kafka_write":         1,
	"label":               2,
	"labjack_read":        4,
	"labjack_write":       4,
	"lineplot":            11,
	"log":                 6,
	"modbus_read":         4,
	"modbus_write":        4,
	"mqtt_read":           3,
	"mqtt_sparkplug_edge": 3,
	"mqtt_write":          3,
	"ni_analog_read":      4,
	"ni_analog_write":     4,
	"ni_chassis":          1,
	"ni_counter_read":     4,
	"ni_device":           2,
	"ni_digital_read":     4,
	"ni_digital_write":    4,
	"opc_read":            3,
	"opc_write":           3,
	"pagerduty_alert":     2,
	"panel":               6,
	"policy":              2,
	"project":             4,
	"schematic":           14,
	"schematic_symbol":    5,
	"secret":              1,
	"sift_stream":         1,
	"table":               7,
}

// beforeTrees reports whether env is a file from before trees. Such a file names each
// record by its key. Its import takes steps that need the Core or that read the version
// of the file, so its write needs the file as it is.
func beforeTrees(env imex.Envelope) bool {
	return env.Version < firstVersions[env.Type]
}

// identify returns env, the file at p, with its type and its name. A file from before
// trees can leave out both. Its name is then the one of the file.
func identify(
	registry *imex.Service,
	env imex.Envelope,
	p string,
) (imex.Envelope, error) {
	var err error
	if env.Type, err = registry.ResolveType(env); err != nil {
		return imex.Envelope{}, err
	}
	if env.Name == "" && beforeTrees(env) {
		env.Name = filename.Stem(p)
	}
	return env, nil
}

// lifter brings the files of a tree to the form that an export writes today. It is not
// safe for concurrent use.
type lifter struct {
	ctx      context.Context
	registry *imex.Service
	// lifted holds each file that the lifter lifted by its texts, since most files of a
	// unit are equal to the ones that it applied last. It holds no file from before
	// trees.
	lifted map[fileTexts]liftedFile
}

// fileTexts are the texts of the file of a record.
type fileTexts struct {
	text string
	// beside is the text of the file beside it. It is "" when hasBeside is false.
	beside    string
	hasBeside bool
}

// liftedFile is the file of a record as an export writes it today.
type liftedFile struct {
	env imex.Envelope
	// text is the text of env. It lacks each part key that the lift made up, since the
	// next lift of the same file makes up another one. The env of a file of today lacks
	// them too.
	text   string
	beside *string
}

func newLifter(ctx context.Context, registry *imex.Service) *lifter {
	return &lifter{
		ctx:      ctx,
		registry: registry,
		lifted:   make(map[fileTexts]liftedFile),
	}
}

// lift returns the file env of a tree as an export writes it today, or as it is when it
// is from before trees. text is the text of the file, and beside is the text of the
// file beside it (imex.Format.Text), or nil. A field that the file leaves out gets its
// default. A link that it leaves out gets the key of a built-in record (isDefault), or
// stays out when it has no default. lift does not look for the records that the links
// name.
func (l *lifter) lift(
	env imex.Envelope,
	text string,
	beside *string,
) (liftedFile, error) {
	if env.Name == "" {
		return liftedFile{}, validate.PathedError(validate.ErrRequired, "name")
	}
	// The name of such a file can come from its path, so its texts do not identify it.
	if beforeTrees(env) {
		return liftedFile{env: env, text: text, beside: beside}, nil
	}
	from := fileTexts{text: text, hasBeside: beside != nil}
	if beside != nil {
		from.beside = *beside
	}
	if to, ok := l.lifted[from]; ok {
		return to, nil
	}
	to, err := l.liftNew(env, text, beside)
	if err != nil {
		return liftedFile{}, err
	}
	l.lifted[from] = to
	return to, nil
}

func (l *lifter) liftNew(
	env imex.Envelope,
	text string,
	beside *string,
) (liftedFile, error) {
	format, err := l.registry.Format(env)
	if err != nil {
		return liftedFile{}, err
	}
	whole, err := putText(env, format, beside)
	if err != nil {
		return liftedFile{}, err
	}
	to, err := l.record(whole)
	if err != nil {
		return liftedFile{}, err
	}
	if env.Version == format.Version {
		if err = checkFields(env.Type, format, text, to); err != nil {
			return liftedFile{}, err
		}
	}
	if to, err = asFile(env, to, format); err != nil {
		return liftedFile{}, err
	}
	var out liftedFile
	if format.Text != (imex.TextFile{}) {
		var (
			source string
			ok     bool
		)
		if to, source, ok, err = to.TakeText(format.Text); err != nil {
			return liftedFile{}, err
		}
		if ok {
			out.beside = &source
		}
	}
	kept, err := to.WithoutNewKeys(text, format.Links)
	if err != nil {
		return liftedFile{}, err
	}
	if out.text, err = encode(kept); err != nil {
		return liftedFile{}, err
	}
	if env.Version == format.Version {
		// The import of a file of today reads each missing key by its own rules.
		out.env, err = decodeText(File{Text: out.text})
		return out, err
	}
	made, err := encode(to)
	if err != nil {
		return liftedFile{}, err
	}
	out.env, err = decodeText(File{Text: made})
	return out, err
}

// record returns env as an export writes its record today, before the export drops the
// fields that no file holds. A link that env leaves out holds noRecord.
func (l *lifter) record(env imex.Envelope) (imex.Envelope, error) {
	paths := newLinkPaths()
	to, err := l.registry.Lift(l.ctx, env.WithDecodeOptions(paths.unmarshalers()))
	if err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			// Lift reads nothing but the file.
			err = errors.Wrap(validate.ErrValidation, err.Error())
		}
		return imex.Envelope{}, err
	}
	return to.Freeze(paths.marshalers())
}

// asFile returns lifted, the record of the file env, with the fields and the links that
// a file holds.
func asFile(env, lifted imex.Envelope, format imex.Format) (imex.Envelope, error) {
	to, err := lifted.WithoutFields(format.Carried...)
	if err != nil {
		return imex.Envelope{}, err
	}
	if to, err = to.MapLinks(recordLinks(format), func(
		_ imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		return name, name.Text != noRecord, nil
	}); err != nil {
		return imex.Envelope{}, err
	}
	shipped, ok := env.Field(imex.BuiltinField)
	if !ok {
		return to, nil
	}
	return to.WithField(imex.BuiltinField, shipped)
}

// checkFields returns a validation error for each field of text, a file of typ at
// today's version, that lifted, the record of the file, does not have. A person writes
// these files, and a misspelled field would have no effect.
func checkFields(
	typ string,
	format imex.Format,
	text string,
	lifted imex.Envelope,
) error {
	encoded, err := encode(lifted)
	if err != nil {
		return err
	}
	var file, record map[string]any
	if err = errors.Join(
		json.Unmarshal([]byte(text), &file), json.Unmarshal([]byte(encoded), &record),
	); err != nil {
		return err
	}
	for _, name := range append([]string{imex.BuiltinField}, format.Carried...) {
		delete(file, name)
	}
	return errors.Join(unknownFields(typ, file, record)...)
}

// unknownFields returns an error for each field of file that record, the value at the
// same place, does not have. A record can lack a field that holds nothing, and the key
// of a part.
func unknownFields(typ string, file, record any, at ...string) []error {
	var unknown []error
	switch file := file.(type) {
	case map[string]any:
		record, ok := record.(map[string]any)
		if !ok {
			return nil
		}
		for _, name := range slices.Sorted(maps.Keys(file)) {
			field := append(slices.Clone(at), name)
			if value, ok := record[name]; ok {
				unknown = append(
					unknown, unknownFields(typ, file[name], value, field...)...,
				)
			} else if name != "key" && !isEmpty(file[name]) {
				unknown = append(unknown, validate.PathedError(errors.Wrapf(
					validate.ErrValidation, "a file of type %s has no such field", typ,
				), field...))
			}
		}
	case []any:
		record, _ := record.([]any)
		for i := range min(len(file), len(record)) {
			unknown = append(unknown, unknownFields(
				typ, file[i], record[i], append(slices.Clone(at), strconv.Itoa(i))...,
			)...)
		}
	}
	return unknown
}

// isEmpty reports whether v, a JSON value, is null, or a list or an object with nothing
// in it.
func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

// putText returns env with beside, the text of the file beside it, in its place. A file
// from before trees holds its text itself.
func putText(
	env imex.Envelope,
	format imex.Format,
	beside *string,
) (imex.Envelope, error) {
	if format.Text == (imex.TextFile{}) || beside == nil && beforeTrees(env) {
		return env, nil
	}
	return env.PutText(format.Text, beside)
}

// noRecord is what an export writes for a link that a record does not hold.
var noRecord = uuid.Nil().String()

// linkPaths holds the paths in one file while the body of the file is in a Go type,
// whose links hold keys. Each path becomes a key that stands for it alone. So the
// migrations of the type can lift a file whose links name no record of this Core.
type linkPaths struct {
	records map[uuid.UUID]string
	// ids holds the whole link of each ID and each page of a schematic, since a link in
	// a file can also name a project.
	ids      map[resource.ID]jsontext.Value
	keys     map[string]channel.Key
	channels map[channel.Key]jsontext.Value
}

func newLinkPaths() *linkPaths {
	return &linkPaths{
		records:  make(map[uuid.UUID]string),
		ids:      make(map[resource.ID]jsontext.Value),
		keys:     make(map[string]channel.Key),
		channels: make(map[channel.Key]jsontext.Value),
	}
}

// unmarshalers returns the JSON options that decode each path as its key.
func (p *linkPaths) unmarshalers() json.Options {
	return json.WithUnmarshalers(json.JoinUnmarshalers(
		json.UnmarshalFromFunc(p.readRecord),
		json.UnmarshalFromFunc(p.readID),
		json.UnmarshalFromFunc(p.readPage),
		json.UnmarshalFromFunc(p.readChannel),
	))
}

// marshalers returns the JSON options that encode the key of each path as the path.
func (p *linkPaths) marshalers() json.Options {
	return json.WithMarshalers(json.JoinMarshalers(
		json.MarshalToFunc(p.writeRecord),
		json.MarshalToFunc(p.writeID),
		json.MarshalToFunc(p.writePage),
		json.MarshalToFunc(p.writeChannel),
	))
}

func (p *linkPaths) readRecord(dec *jsontext.Decoder, k *uuid.UUID) error {
	if dec.PeekKind() != '"' {
		return errors.ErrUnsupported
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	text := tok.String()
	if *k, err = uuid.Parse(text); err != nil {
		*k = standIn(text)
	}
	p.records[*k] = text
	return nil
}

// standIn returns the key that stands for path. Equal paths give equal keys in every
// file, so a key that a migration derives from one is equal too.
func standIn[T ~string | ~[]byte](path T) uuid.UUID {
	sum := sha256.Sum256([]byte(path))
	return uuid.UUID(sum[:len(uuid.UUID{})])
}

func (p *linkPaths) writeRecord(enc *jsontext.Encoder, k uuid.UUID) error {
	text, ok := p.records[k]
	if !ok {
		return errors.ErrUnsupported
	}
	return enc.WriteToken(jsontext.String(text))
}

func (p *linkPaths) readID(dec *jsontext.Decoder, id *resource.ID) error {
	if dec.PeekKind() != '{' {
		return errors.ErrUnsupported
	}
	v, err := dec.ReadValue()
	if err != nil {
		return err
	}
	var link struct {
		Type resource.Type `json:"type"`
	}
	if err = json.Unmarshal(v, &link); err != nil {
		return err
	}
	*id = resource.ID{Type: link.Type, Key: standIn(v).String()}
	p.ids[*id] = v.Clone()
	return nil
}

func (p *linkPaths) writeID(enc *jsontext.Encoder, id resource.ID) error {
	v, ok := p.ids[id]
	if !ok {
		return errors.ErrUnsupported
	}
	return enc.WriteValue(v)
}

// readPage reads a page, which is a resource ID in a type of its own.
func (p *linkPaths) readPage(dec *jsontext.Decoder, page *schematic.Page) error {
	var id resource.ID
	if err := p.readID(dec, &id); err != nil {
		return err
	}
	*page = schematic.Page{Type: schematic.PageType(id.Type), Key: id.Key}
	return nil
}

// writePage writes noRecord for a page that the file does not hold. An empty key is
// that of a reference to no page, which a file can hold.
func (p *linkPaths) writePage(enc *jsontext.Encoder, page schematic.Page) error {
	id := resource.ID{Type: resource.Type(page.Type), Key: page.Key}
	if v, ok := p.ids[id]; ok {
		return enc.WriteValue(v)
	}
	id.Key = noRecord
	return json.MarshalEncode(enc, id)
}

func (p *linkPaths) readChannel(dec *jsontext.Decoder, k *channel.Key) error {
	if kind := dec.PeekKind(); kind != '"' && kind != '0' {
		return errors.ErrUnsupported
	}
	v, err := dec.ReadValue()
	if err != nil {
		return err
	}
	if string(v) == "0" {
		*k = 0
		return nil
	}
	key, ok := p.keys[string(v)]
	if !ok {
		key = channel.Key(len(p.keys) + 1)
		p.keys[string(v)], p.channels[key] = key, v.Clone()
	}
	*k = key
	return nil
}

func (p *linkPaths) writeChannel(enc *jsontext.Encoder, k channel.Key) error {
	v, ok := p.channels[k]
	if !ok {
		return errors.ErrUnsupported
	}
	return enc.WriteValue(v)
}
