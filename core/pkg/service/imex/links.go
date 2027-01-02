// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/validate"
)

// Link is a field of a file that names another record.
type Link struct {
	// Path is the path of the field, in the form that Envelope.Encode takes. The step
	// "**" stands for any number of steps, or none, in a structure that holds itself.
	Path string
	// Type is the type of the record that the field names. It is "" when ID is true.
	Type resource.Type
	// ID reports that the field holds a resource ID, whose type says which record it
	// names. It can name a record of any project. An ID with an empty key names no
	// record.
	ID bool
	// Item reports that the item of a list that holds the field is nothing without it.
	// When no path can name the record, a file leaves out the whole item.
	Item bool
	// Union is the path of the field that selects the variant of a union, when only
	// some of its variants hold the link. It is "" for any other link.
	Union string
	// Variants are the values of the field at Union that hold the link.
	Variants []string
}

func (l Link) same(other Link) bool {
	return l.Path == other.Path && l.Type == other.Type && l.Union == other.Union
}

// Name is what a link holds: the key of a record in the Core, and its path in a file of
// a tree.
type Name struct {
	// Text is the key or the path.
	Text string
	// Project is the name of the project that holds the record, for the path of a link
	// that holds a resource ID. It is "" for a global record and any other link.
	Project string
}

// Format is the form of the file that an export writes for a record of one type.
type Format struct {
	// Type is the resource type of the record.
	Type resource.Type
	// Version is the version that the export stamps on the file.
	Version Version
	// Definition is the name of the schema of the record in the schemas that Oracle
	// writes. It is "" for a type with no file in a tree.
	Definition string
	// Absent are the top-level fields of Definition that no file holds, or that a file
	// holds in the form that Added gives.
	Absent []string
	// Added are the schemas of the top-level fields of the file that Definition does
	// not hold, or that Absent takes away, by their names.
	Added map[string]*jsonschema.Schema
	// Links are the fields of the file that name other records.
	Links []Link
	// Text describes the text that a tree keeps in a file beside the file of a record.
	// It is zero for a type with no such text.
	Text TextFile
	// Builtins are the keys of the records of the type that every Core has, by the name
	// that each one ships with. A file of a tree gives that name in BuiltinField, so a
	// person can rename the record.
	Builtins map[string]string
	// Carried are the top-level fields of the file that hold copies of the records that
	// Links name. A file of a tree leaves them out.
	Carried []string
	// List is the name of the list in the one file that holds the records of a folder
	// in a tree, such as "colors". It is "" for a type with one file for each record.
	List string
	// Part names the record of another type that an entry of List can hold in one of
	// its fields, such as the calculation of a channel. It is nil for a type whose
	// entries hold no other record.
	Part *Part
}

// BuiltinField is the field of a file of a tree that holds the name that a built-in
// record ships with.
const BuiltinField = "builtin"

// mapFunc is the change of MapLinks.
type mapFunc func(l Link, at []string, from Name) (to Name, keep bool, err error)

// MapLinks returns e with the name in each field of links replaced by the name that
// change returns for it. change takes the link, the path of the field in the body, and
// the name that it holds. The link has the type of the record, also when it holds a
// resource ID. When keep is false, the field, or the item of its list, is left out, and
// so is the item that holds the field of a link with Item. A field that holds neither a
// text nor a resource ID stays as it is. The name is zero for an ID with an empty key,
// which names no record. e must have been unmarshaled, or returned by Freeze.
func (e *Envelope) MapLinks(
	links []Link,
	change func(l Link, at []string, from Name) (to Name, keep bool, err error),
) (Envelope, error) {
	return e.edit(func(body jsontext.Value) (jsontext.Value, error) {
		return mapLinks(body, links, nil, change)
	})
}

// edit returns e with the body that change returns for its body. e must have been
// unmarshaled, or returned by Freeze.
func (e *Envelope) edit(
	change func(body jsontext.Value) (jsontext.Value, error),
) (Envelope, error) {
	c := *e
	var err error
	if e.encoded != nil {
		c.encoded, err = change(e.encoded)
	} else {
		err = c.setRaw(change(e.raw))
	}
	if err != nil {
		return Envelope{}, err
	}
	return c, nil
}

// WithField returns e with the top-level field name set to text, after the headers. e
// must have been unmarshaled, or returned by Freeze.
func (e *Envelope) WithField(name, text string) (Envelope, error) {
	value, err := json.Marshal(text)
	if err != nil {
		return Envelope{}, err
	}
	return e.editFields(func(fields []child) []child {
		fields = slices.DeleteFunc(fields, func(c child) bool { return c.name == name })
		after := 0
		for i, c := range fields {
			if isHeader(c.name) {
				after = i + 1
			}
		}
		return slices.Insert(fields, after, child{name: name, value: value})
	})
}

// WithoutFields returns e without the top-level fields names. e must have been
// unmarshaled, or returned by Freeze.
func (e *Envelope) WithoutFields(names ...string) (Envelope, error) {
	return e.editFields(func(fields []child) []child {
		return slices.DeleteFunc(fields, func(c child) bool {
			return slices.Contains(names, c.name)
		})
	})
}

// Field returns the text of the top-level field name of an envelope that was
// unmarshaled, and false when it holds no text there.
func (e *Envelope) Field(name string) (string, bool) {
	text, ok := e.body[name].(string)
	return text, ok
}

func (e *Envelope) editFields(change func([]child) []child) (Envelope, error) {
	return e.edit(func(body jsontext.Value) (jsontext.Value, error) {
		fields, err := childrenOf(body)
		if err != nil {
			return nil, err
		}
		return joined('{', change(fields))
	})
}

// isHeader reports whether name is one of the fields that every file starts with.
func isHeader(name string) bool {
	return name == "version" || name == "type" || name == "name"
}

// WithoutNewKeys returns e without the key of each part that holds a UUID which is not
// in old, the text that e was lifted from. A lift makes up such a key for a part of a
// version that had none, and the next lift makes up another one. A key that another
// field of e names stays, and so does each field of links. A part whose key is empty or
// the nil UUID has none. e must have been returned by Freeze.
func (e *Envelope) WithoutNewKeys(old string, links []Link) (Envelope, error) {
	return e.edit(func(body jsontext.Value) (jsontext.Value, error) {
		return withoutKeys(body, links, func(key string) bool {
			k, err := uuid.Parse(key)
			return key == "" || err == nil && !strings.Contains(old, key) &&
				(k == uuid.Nil() || bytes.Count(body, []byte(key)) == 1)
		})
	})
}

// withoutKeys returns v without each field "key" at any depth that holds a text for
// which drop returns true. It changes no field of links.
func withoutKeys(
	v jsontext.Value,
	links []Link,
	drop func(key string) bool,
) (jsontext.Value, error) {
	children, err := childrenOf(v)
	if err != nil || children == nil {
		return v, err
	}
	if links, err = held(links, children); err != nil {
		return nil, err
	}
	kept := children[:0]
	for _, c := range children {
		rest, _, linked := follow(links, c.name)
		if linked {
			kept = append(kept, c)
			continue
		}
		if c.name == "key" && c.value.Kind() == '"' {
			key, err := c.text()
			if err != nil {
				return nil, err
			}
			if drop(key) {
				continue
			}
		}
		if c.value, err = withoutKeys(c.value, rest, drop); err != nil {
			return nil, err
		}
		kept = append(kept, c)
	}
	return joined(v.Kind(), kept)
}

// setRaw replaces the body of an unmarshaled envelope.
func (e *Envelope) setRaw(raw jsontext.Value, err error) error {
	if err != nil {
		return err
	}
	e.raw, e.body = raw, nil
	return json.Unmarshal(raw, &e.body, decodeOptions)
}

// mapLinks returns v with the name in each field of links replaced by the name that
// change returns for it. It returns nil when v is an item that its list leaves out.
func mapLinks(
	v jsontext.Value,
	links []Link,
	at []string,
	change mapFunc,
) (jsontext.Value, error) {
	if len(links) == 0 {
		return v, nil
	}
	children, err := childrenOf(v)
	if err != nil || children == nil {
		return v, err
	}
	if links, err = held(links, children); err != nil {
		return nil, err
	}
	kept := children[:0]
	for i, c := range children {
		step := c.name
		if v.Kind() == '[' {
			step = strconv.Itoa(i)
		}
		here := append(slices.Clip(at), step)
		rest, l, linked := follow(links, c.name)
		var keep bool
		if linked {
			c.value, keep, err = mapLink(c, l, here, change)
		} else {
			c.value, err = mapLinks(c.value, rest, here, change)
			keep = c.value != nil
		}
		if err != nil {
			return nil, err
		}
		if keep {
			kept = append(kept, c)
		} else if linked && l.Item {
			return nil, nil
		}
	}
	return joined(v.Kind(), kept)
}

// mapLink returns the value that change gives for c, the field of l at the path at. It
// returns false when change leaves the field out.
func mapLink(
	c child,
	l Link,
	at []string,
	change mapFunc,
) (jsontext.Value, bool, error) {
	if l.ID {
		return mapID(c, l, at, change)
	}
	if c.value.Kind() != '"' {
		return c.value, true, nil
	}
	text, err := c.text()
	if err != nil {
		return nil, false, err
	}
	to, keep, err := change(l, at, Name{Text: text})
	if err != nil || !keep {
		return nil, false, err
	}
	v, err := json.Marshal(to.Text)
	return v, err == nil, err
}

// linkedID is a resource ID in a file. In a file of a tree, Key holds the path of the
// record in the files of Project.
type linkedID struct {
	Type    resource.Type `json:"type"`
	Project string        `json:"project,omitzero"`
	Key     *string       `json:"key"`
}

// mapID is mapLink for a field that holds a resource ID. An ID with no key names every
// record of its type to some readers, such as an access policy. So mapID fails on an ID
// with a missing key or a field that it does not know, which a person can write in
// error.
func mapID(
	c child,
	l Link,
	at []string,
	change mapFunc,
) (jsontext.Value, bool, error) {
	if c.value.Kind() != '{' {
		return c.value, true, nil
	}
	var id linkedID
	err := json.Unmarshal(c.value, &id, decodeOptions, json.RejectUnknownMembers(true))
	if err != nil {
		return nil, false, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "%s", err), at...,
		)
	}
	if id.Key == nil {
		return nil, false, validate.PathedError(
			validate.ErrRequired, append(at, "key")...,
		)
	}
	l.Type = id.Type
	to, keep, err := change(l, at, Name{Text: *id.Key, Project: id.Project})
	if err != nil || !keep {
		return nil, false, err
	}
	id.Key, id.Project = &to.Text, to.Project
	v, err := json.Marshal(id)
	return v, err == nil, err
}

// held returns the links that an object with the fields children can hold: it leaves
// out each link of a variant that the object is not.
func held(links []Link, children []child) ([]Link, error) {
	var out []Link
	for _, l := range links {
		if l.Union != "" && !strings.Contains(l.Union, ".") {
			i := slices.IndexFunc(children, func(c child) bool {
				return c.name == l.Union
			})
			if i < 0 || children[i].value.Kind() != '"' {
				continue
			}
			variant, err := children[i].text()
			if err != nil {
				return nil, err
			}
			if !slices.Contains(l.Variants, variant) {
				continue
			}
			l.Union, l.Variants = "", nil
		}
		out = append(out, l)
	}
	return out, nil
}

// follow returns the rest of each link that goes on below the child with the name, and
// the link that ends there.
func follow(links []Link, name string) (rest []Link, end Link, ok bool) {
	for _, l := range links {
		first, after, more := strings.Cut(l.Path, ".")
		if first == anySteps {
			rest = append(rest, l)
			first, after, more = strings.Cut(after, ".")
			_, l.Union, _ = strings.Cut(l.Union, ".")
		}
		if first != name && first != anyStep {
			continue
		}
		if !more {
			return nil, l, true
		}
		l.Path = after
		_, l.Union, _ = strings.Cut(l.Union, ".")
		rest = append(rest, l)
	}
	return rest, Link{}, false
}

// Keep returns e with what the file of stored leaves out, as stored holds it: each
// field that Encode omitted, whatever e holds there, and each field of links whose key
// unnamed returns true for, when e holds nothing there. An object or a part that e does
// not hold stays out, with the links in it. Two items of a list are one part when they
// hold the same key, or the same channel on the same y-axis when one of them has no
// key. An item that Keep puts back goes after the one that it follows in stored. e must
// have been unmarshaled, and Encode must have built stored. opts are the options that
// write the channel links of stored.
func (e *Envelope) Keep(
	stored Envelope,
	links []Link,
	unnamed func(l Link, key string) (bool, error),
	opts ...json.Options,
) (Envelope, error) {
	whole, omit := stored.whole()
	from, err := json.Marshal(whole, opts...)
	if err != nil {
		return Envelope{}, errors.Wrap(err, "encode stored body")
	}
	// An item whose link a name fits stays in from, without the link: the items that
	// keep puts back take their place from it.
	fields := slices.Clone(links)
	for i := range fields {
		fields[i].Item = false
	}
	if from, err = mapLinks(from, fields, nil, func(
		l Link,
		_ []string,
		name Name,
	) (Name, bool, error) {
		if l.ID && name.Text == "" {
			return name, false, nil
		}
		keep, err := unnamed(l, name.Text)
		return name, keep, err
	}); err != nil {
		return Envelope{}, err
	}
	c := *e
	if err = c.setRaw(keep(e.raw, from, omit, links)); err != nil {
		return Envelope{}, err
	}
	return c, nil
}

// whole returns e with every field that Encode omitted, and the path of each of them.
func (e *Envelope) whole() (Envelope, []string) {
	c := *e
	c.encoded = nil
	c.members = slices.Concat(e.members, e.omitted)
	var omit []string
	for i, m := range e.members {
		for _, path := range m.omit {
			omit = append(omit, m.name+"."+path)
		}
		c.members[i].omit = nil
	}
	for _, m := range e.omitted {
		omit = append(omit, m.name)
	}
	return c, omit
}

// keep returns v with the value at each path of omit taken from stored, and the value
// at each path of links taken from stored when v holds none.
func keep(
	v, stored jsontext.Value,
	omit []string,
	links []Link,
) (jsontext.Value, error) {
	if len(omit)+len(links) == 0 || v.Kind() != stored.Kind() {
		return v, nil
	}
	children, err := childrenOf(v)
	if err != nil {
		return nil, err
	}
	from, err := childrenOf(stored)
	if err != nil || from == nil {
		return v, err
	}
	// A value of one variant says nothing about a field of another.
	inFile, err := held(links, children)
	if err != nil {
		return nil, err
	}
	inStored, err := held(links, from)
	if err != nil {
		return nil, err
	}
	links = slices.DeleteFunc(inFile, func(l Link) bool {
		return !slices.ContainsFunc(inStored, l.same)
	})
	if v.Kind() == '{' {
		children = slices.DeleteFunc(children, func(c child) bool {
			_, taken := below(omit, c.name)
			return taken
		})
	}
	next := 0
	for _, s := range from {
		omit, taken := below(omit, s.name)
		links, _, linked := follow(links, s.name)
		i := slices.IndexFunc(children, s.same)
		if i < 0 {
			holds, err := holdsLink(links, s.value)
			if err != nil {
				return nil, err
			}
			if taken || linked || holds {
				children = slices.Insert(children, next, s)
				next++
			}
			continue
		}
		next = i + 1
		if children[i].value, err = keep(
			children[i].value, s.value, omit, links,
		); err != nil {
			return nil, err
		}
	}
	return joined(v.Kind(), children)
}

// holdsLink returns whether v is a list or a map whose items are links, with an item,
// or an item with the field of a link with Item.
func holdsLink(links []Link, v jsontext.Value) (bool, error) {
	links = slices.DeleteFunc(slices.Clone(links), func(l Link) bool {
		return !l.Item && l.Path != anyStep
	})
	if len(links) == 0 {
		return false, nil
	}
	children, err := childrenOf(v)
	if err != nil {
		return false, err
	}
	if links, err = held(links, children); err != nil {
		return false, err
	}
	return slices.ContainsFunc(children, func(c child) bool {
		_, _, linked := follow(links, c.name)
		return linked
	}), nil
}

// child is a field of a JSON object or an item of a JSON list.
type child struct {
	// name is the name of the field, or anyStep for an item.
	name string
	// key and channel tell apart the items of a list that are objects. key is the text
	// of the key field. channel is the text of the channel of an entry of a log, or of
	// the y-axis and the channel of a line of a line plot.
	key     string
	channel string
	value   jsontext.Value
}

// same returns whether c and other are the same field, the same part of a list, or
// equal items of a list of texts.
func (c child) same(other child) bool {
	if c.name != anyStep {
		return c.name == other.name
	}
	if c.key != "" && other.key != "" {
		return c.key == other.key
	}
	if c.channel != "" {
		return c.channel == other.channel
	}
	return c.value.Kind() == '"' && bytes.Equal(c.value, other.value)
}

// text returns the text of c, a JSON string.
func (c child) text() (string, error) {
	var text string
	err := json.Unmarshal(c.value, &text, decodeOptions)
	return text, err
}

// childrenOf returns the fields or the items of v in order, or nil when v is not an
// object or a list.
func childrenOf(v jsontext.Value) ([]child, error) {
	kind := v.Kind()
	if kind != '{' && kind != '[' {
		return nil, nil
	}
	dec := jsontext.NewDecoder(bytes.NewReader(v), decodeOptions)
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	children := make([]child, 0)
	for next := dec.PeekKind(); next != '}' && next != ']'; next = dec.PeekKind() {
		c := child{name: anyStep}
		if kind == '{' {
			name, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			c.name = name.String()
		}
		value, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		c.value = value.Clone()
		if kind == '[' && next == '{' {
			var part struct {
				Key      jsontext.Value `json:"key"`
				Channel  jsontext.Value `json:"channel"`
				YAxis    jsontext.Value `json:"y_axis"`
				YChannel jsontext.Value `json:"y_channel"`
			}
			if err := json.Unmarshal(c.value, &part, decodeOptions); err != nil {
				return nil, err
			}
			c.key, c.channel = string(part.Key), string(part.Channel)
			if part.YChannel != nil {
				c.channel = string(part.YAxis) + string(part.YChannel)
			}
		}
		children = append(children, c)
	}
	return children, nil
}

// joined returns the object or the list that holds children.
func joined(kind jsontext.Kind, children []child) (jsontext.Value, error) {
	var b bytes.Buffer
	enc := jsontext.NewEncoder(&b, decodeOptions)
	end := jsontext.EndObject
	begin := jsontext.BeginObject
	if kind == '[' {
		begin, end = jsontext.BeginArray, jsontext.EndArray
	}
	if err := enc.WriteToken(begin); err != nil {
		return nil, err
	}
	for _, c := range children {
		if kind == '{' {
			if err := enc.WriteToken(jsontext.String(c.name)); err != nil {
				return nil, err
			}
		}
		if err := enc.WriteValue(c.value); err != nil {
			return nil, err
		}
	}
	if err := enc.WriteToken(end); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
