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
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// lifter brings the files of a tree to the form that an export writes today. It is not
// safe for concurrent use.
type lifter struct {
	ctx      context.Context
	registry *imex.Service
	// lifted holds each file that the lifter lifted by its texts, since most files of a
	// unit are equal to the ones that it applied last.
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

// lift returns the file env of a tree as an export writes it today. text is the text of
// the file, and beside is the text of the file beside it (imex.Format.Text), or nil. A
// field that the file leaves out gets its default, but a link that it leaves out stays
// out. lift does not look for the records that the links name.
func (l *lifter) lift(
	env imex.Envelope,
	text string,
	beside *string,
) (liftedFile, error) {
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
	if env.Name == "" {
		return liftedFile{}, validate.PathedError(validate.ErrRequired, "name")
	}
	format, err := l.registry.Format(env)
	if err != nil {
		return liftedFile{}, err
	}
	whole, err := putText(env, format, beside)
	if err != nil {
		return liftedFile{}, err
	}
	paths := newLinkPaths()
	to, err := l.registry.Lift(l.ctx, whole.WithDecodeOptions(paths.unmarshalers()))
	if err != nil {
		return liftedFile{}, err
	}
	if to, err = to.Freeze(paths.marshalers()); err != nil {
		return liftedFile{}, err
	}
	if to, err = to.WithoutFields(format.Carried...); err != nil {
		return liftedFile{}, err
	}
	if to, err = to.MapLinks(recordLinks(format), func(
		_ imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		return name, name.Text != noRecord, nil
	}); err != nil {
		return liftedFile{}, err
	}
	if shipped, ok := env.Field(imex.BuiltinField); ok {
		if to, err = to.WithField(imex.BuiltinField, shipped); err != nil {
			return liftedFile{}, err
		}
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

// putText returns env with beside, the text of the file beside it, in its place.
func putText(
	env imex.Envelope,
	format imex.Format,
	beside *string,
) (imex.Envelope, error) {
	if format.Text == (imex.TextFile{}) {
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
	// ids holds the whole link of each ID, since a link in a file can also name a
	// project.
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
		json.UnmarshalFromFunc(p.readChannel),
	))
}

// marshalers returns the JSON options that encode the key of each path as the path.
func (p *linkPaths) marshalers() json.Options {
	return json.WithMarshalers(json.JoinMarshalers(
		json.MarshalToFunc(p.writeRecord),
		json.MarshalToFunc(p.writeID),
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
