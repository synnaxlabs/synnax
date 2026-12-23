// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/set"
)

const (
	// xtceMaxBits bounds the bits a packet can hold, as a field's start bit is a
	// uint16.
	xtceMaxBits = 1 << 16
	// xtceMaxEntries bounds the entries that an import lays out across its messages,
	// as containers that include each other twice can double the entries at each level.
	xtceMaxEntries = 1 << 20
)

// The structs below read an XTCE document by the local names of its elements, so a
// document in the XTCE 1.2 namespace, an older one, or none reads the same. A pointer
// to xtceElement marks an element that the import reads only to refuse.

type xtceElement struct{}

type xtceSystem struct {
	XMLName   xml.Name
	Name      string       `xml:"name,attr"`
	Telemetry xtceMetaData `xml:"TelemetryMetaData"`
	Command   xtceMetaData `xml:"CommandMetaData"`
	Systems   []xtceSystem `xml:"SpaceSystem"`
}

type xtceMetaData struct {
	TypeSet    xtceTypeSet     `xml:"ParameterTypeSet"`
	Parameters []xtceParameter `xml:"ParameterSet>Parameter"`
	Containers []xtceContainer `xml:"ContainerSet>SequenceContainer"`
}

type xtceTypeSet struct {
	Types []xtceType `xml:",any"`
}

type xtceType struct {
	XMLName      xml.Name
	Name         string            `xml:"name,attr"`
	BaseType     string            `xml:"baseType,attr"`
	OneString    *string           `xml:"oneStringValue,attr"`
	ZeroString   *string           `xml:"zeroStringValue,attr"`
	Units        []xtceUnit        `xml:"UnitSet>Unit"`
	Integer      *xtceEncoding     `xml:"IntegerDataEncoding"`
	Float        *xtceEncoding     `xml:"FloatDataEncoding"`
	Binary       *xtceElement      `xml:"BinaryDataEncoding"`
	String       *xtceElement      `xml:"StringDataEncoding"`
	ValidRange   *xtceRange        `xml:"ValidRange"`
	Enumerations []xtceEnumeration `xml:"EnumerationList>Enumeration"`
}

type xtceUnit struct {
	Form string `xml:"form,attr"`
	Text string `xml:",chardata"`
}

type xtceEncoding struct {
	SizeInBits         string          `xml:"sizeInBits,attr"`
	Encoding           string          `xml:"encoding,attr"`
	ByteOrder          string          `xml:"byteOrder,attr"`
	BitOrder           string          `xml:"bitOrder,attr"`
	ByteOrderList      *xtceElement    `xml:"ByteOrderList"`
	Calibrator         *xtceCalibrator `xml:"DefaultCalibrator"`
	ContextCalibrators *xtceElement    `xml:"ContextCalibratorList"`
}

type xtceCalibrator struct {
	Polynomial *xtcePolynomial `xml:"PolynomialCalibrator"`
	Spline     *xtceElement    `xml:"SplineCalibrator"`
	Math       *xtceElement    `xml:"MathOperationCalibrator"`
}

type xtcePolynomial struct {
	Terms []xtceTerm `xml:"Term"`
}

type xtceTerm struct {
	Coefficient string `xml:"coefficient,attr"`
	Exponent    string `xml:"exponent,attr"`
}

type xtceRange struct {
	MinInclusive        string `xml:"minInclusive,attr"`
	MaxInclusive        string `xml:"maxInclusive,attr"`
	MinExclusive        string `xml:"minExclusive,attr"`
	MaxExclusive        string `xml:"maxExclusive,attr"`
	AppliesToCalibrated string `xml:"validRangeAppliesToCalibrated,attr"`
}

type xtceEnumeration struct {
	Value    string `xml:"value,attr"`
	MaxValue string `xml:"maxValue,attr"`
	Label    string `xml:"label,attr"`
}

type xtceParameter struct {
	Name    string `xml:"name,attr"`
	TypeRef string `xml:"parameterTypeRef,attr"`
}

type xtceContainer struct {
	Name           string        `xml:"name,attr"`
	Abstract       string        `xml:"abstract,attr"`
	EntryList      xtceEntryList `xml:"EntryList"`
	Base           *xtceBase     `xml:"BaseContainer"`
	BinaryEncoding *xtceElement  `xml:"BinaryEncoding"`
}

type xtceEntryList struct {
	Entries []xtceEntry `xml:",any"`
}

type xtceEntry struct {
	XMLName      xml.Name
	ParameterRef string        `xml:"parameterRef,attr"`
	ContainerRef string        `xml:"containerRef,attr"`
	Location     *xtceLocation `xml:"LocationInContainerInBits"`
	Repeat       *xtceElement  `xml:"RepeatEntry"`
	Include      *xtceElement  `xml:"IncludeCondition"`
}

type xtceLocation struct {
	Reference string  `xml:"referenceLocation,attr"`
	Fixed     *string `xml:"FixedValue"`
}

type xtceBase struct {
	ContainerRef string        `xml:"containerRef,attr"`
	Restriction  *xtceCriteria `xml:"RestrictionCriteria"`
}

type xtceCriteria struct {
	Comparison *xtceComparison     `xml:"Comparison"`
	List       *xtceComparisonList `xml:"ComparisonList"`
	Boolean    *xtceElement        `xml:"BooleanExpression"`
	Custom     *xtceElement        `xml:"CustomAlgorithm"`
	Next       *xtceElement        `xml:"NextContainer"`
}

type xtceComparisonList struct {
	Comparisons []xtceComparison `xml:"Comparison"`
}

type xtceComparison struct {
	ParameterRef  string `xml:"parameterRef,attr"`
	Value         string `xml:"value,attr"`
	Operator      string `xml:"comparisonOperator,attr"`
	UseCalibrated string `xml:"useCalibratedValue,attr"`
	Instance      string `xml:"instance,attr"`
}

// xtceScope indexes the items of one SpaceSystem by name.
type xtceScope struct {
	name       string
	parent     *xtceScope
	children   map[string]*xtceScope
	types      map[string]*xtceType
	parameters map[string]*xtceParam
	containers map[string]*xtceSeq
}

type xtceParam struct {
	name    string
	typeRef string
	scope   *xtceScope
	// typ is the type that typeRef names, looked up at the first layout of the
	// parameter, as a lookup walks the SpaceSystem tree.
	typ *xtceType
}

type xtceSeq struct {
	def   *xtceContainer
	scope *xtceScope
	// path is the absolute name reference of the container, such as /Sat/Packet.
	path string
	// base is the container that this one extends, if any.
	base *xtceSeq
	// refs holds the item that each entry of the EntryList refers to.
	refs []xtceRef
}

// xtceRef is the parameter or the container that an entry refers to.
type xtceRef struct {
	param     *xtceParam
	container *xtceSeq
}

// resolve looks up the references of c, so that a layout does no lookups.
func (c *xtceSeq) resolve() error {
	if b := c.def.Base; b != nil {
		base, ok := lookup(c.scope, b.ContainerRef, containersOf)
		if !ok {
			return dataErrorf(
				"%s: base container %q does not exist", c.path, b.ContainerRef,
			)
		}
		c.base = base
	}
	c.refs = make([]xtceRef, len(c.def.EntryList.Entries))
	for i, e := range c.def.EntryList.Entries {
		switch e.XMLName.Local {
		case "ParameterRefEntry":
			p, ok := lookup(c.scope, e.ParameterRef, parametersOf)
			if !ok {
				return dataErrorf(
					"%s: parameter %q does not exist", c.path, e.ParameterRef,
				)
			}
			c.refs[i].param = p
		case "ContainerRefEntry":
			included, ok := lookup(c.scope, e.ContainerRef, containersOf)
			if !ok {
				return dataErrorf(
					"%s: container %q does not exist", c.path, e.ContainerRef,
				)
			}
			c.refs[i].container = included
		}
	}
	return nil
}

func typesOf(s *xtceScope) map[string]*xtceType       { return s.types }
func parametersOf(s *xtceScope) map[string]*xtceParam { return s.parameters }
func containersOf(s *xtceScope) map[string]*xtceSeq   { return s.containers }

// parseXTCE parses an XTCE document into one binary message for each telemetry
// sequence container that is not abstract and that no other container extends or
// includes. Base containers and included containers are laid out in place. A container
// takes as its identifier the one equality comparison of the restriction nearest to it
// in its chain of base containers. Integer and float encodings become binary fields,
// with a linear polynomial calibrator as their scale and offset. Every message and
// field gets a new key. A feature that the import does not read fails the import and
// names the container and the parameter that use it. Errors are scoped to the "data"
// path.
func parseXTCE(data []byte) ([]Message, error) {
	var root xtceSystem
	if err := xml.Unmarshal(data, &root); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, dataErrorf("the document is empty")
		}
		return nil, dataErrorf("%s", err.Error())
	}
	if root.XMLName.Local != "SpaceSystem" {
		return nil, dataErrorf(
			"the root element is %s, not SpaceSystem", root.XMLName.Local,
		)
	}
	var order []*xtceSeq
	if _, err := newXTCEScope(&root, nil, "", &order); err != nil {
		return nil, err
	}
	return xtceMessages(order)
}

// newXTCEScope indexes s and its descendants, and appends their telemetry containers
// to order in document order.
func newXTCEScope(
	s *xtceSystem,
	parent *xtceScope,
	parentPath string,
	order *[]*xtceSeq,
) (*xtceScope, error) {
	path := parentPath + "/" + s.Name
	scope := &xtceScope{
		name:       s.Name,
		parent:     parent,
		children:   make(map[string]*xtceScope, len(s.Systems)),
		types:      make(map[string]*xtceType),
		parameters: make(map[string]*xtceParam),
		containers: make(map[string]*xtceSeq),
	}
	for _, md := range []*xtceMetaData{&s.Telemetry, &s.Command} {
		if err := scope.index(path, md); err != nil {
			return nil, err
		}
	}
	for i := range s.Telemetry.Containers {
		c := &s.Telemetry.Containers[i]
		if err := xtceNamed(path, "SequenceContainer", c.Name); err != nil {
			return nil, err
		}
		if _, ok := scope.containers[c.Name]; ok {
			return nil, dataErrorf(
				"%s has more than one container named %s", path, c.Name,
			)
		}
		seq := &xtceSeq{def: c, scope: scope, path: path + "/" + c.Name}
		scope.containers[c.Name] = seq
		*order = append(*order, seq)
	}
	for i := range s.Systems {
		child, err := newXTCEScope(&s.Systems[i], scope, path, order)
		if err != nil {
			return nil, err
		}
		if _, ok := scope.children[child.name]; ok {
			return nil, dataErrorf(
				"%s has more than one SpaceSystem named %s", path, child.name,
			)
		}
		scope.children[child.name] = child
	}
	return scope, nil
}

// index adds the parameter types and parameters of md to s, the SpaceSystem at path.
func (s *xtceScope) index(path string, md *xtceMetaData) error {
	for i := range md.TypeSet.Types {
		t := &md.TypeSet.Types[i]
		if err := xtceNamed(path, t.XMLName.Local, t.Name); err != nil {
			return err
		}
		if _, ok := s.types[t.Name]; ok {
			return dataErrorf("%s has more than one type named %s", path, t.Name)
		}
		s.types[t.Name] = t
	}
	for _, p := range md.Parameters {
		if err := xtceNamed(path, "Parameter", p.Name); err != nil {
			return err
		}
		if _, ok := s.parameters[p.Name]; ok {
			return dataErrorf("%s has more than one parameter named %s", path, p.Name)
		}
		s.parameters[p.Name] = &xtceParam{name: p.Name, typeRef: p.TypeRef, scope: s}
	}
	return nil
}

// xtceNamed returns an error when an item of the given kind in the SpaceSystem at path
// has no name.
func xtceNamed(path, kind, name string) error {
	if strings.TrimSpace(name) == "" {
		return dataErrorf("%s has a %s with no name", path, kind)
	}
	return nil
}

// lookup resolves an XTCE name reference made from the scope from. A reference with a
// path walks the SpaceSystem tree from the root when it starts with a slash, and from
// from otherwise. A bare name names an item of from, or else of its nearest ancestor
// that holds one.
func lookup[T any](
	from *xtceScope,
	ref string,
	items func(*xtceScope) map[string]T,
) (T, bool) {
	var zero T
	ref = strings.TrimSpace(ref)
	i := strings.LastIndex(ref, "/")
	if i < 0 {
		for s := from; s != nil; s = s.parent {
			if v, ok := items(s)[ref]; ok {
				return v, true
			}
		}
		return zero, false
	}
	s := from
	if strings.HasPrefix(ref, "/") {
		root := from
		for root.parent != nil {
			root = root.parent
		}
		s = &xtceScope{children: map[string]*xtceScope{root.name: root}}
	}
	for seg := range strings.SplitSeq(ref[:i], "/") {
		switch seg {
		case "", ".":
		case "..":
			if s.parent == nil {
				return zero, false
			}
			s = s.parent
		default:
			child, ok := s.children[seg]
			if !ok {
				return zero, false
			}
			s = child
		}
	}
	v, ok := items(s)[ref[i+1:]]
	return v, ok
}

// xtceMessages lays out each container of order that is a message.
func xtceMessages(order []*xtceSeq) ([]Message, error) {
	parts := make(set.Set[*xtceSeq])
	for _, c := range order {
		if err := c.resolve(); err != nil {
			return nil, err
		}
		if c.base != nil {
			parts.Add(c.base)
		}
		for _, r := range c.refs {
			if r.container != nil {
				parts.Add(r.container)
			}
		}
	}
	var seqs []*xtceSeq
	names := make(map[string]int)
	for _, c := range order {
		if !xtceTrue(c.def.Abstract) && !parts.Contains(c) {
			seqs = append(seqs, c)
			names[c.def.Name]++
		}
	}
	if len(seqs) == 0 {
		return nil, dataErrorf(
			"the document has no telemetry container that is not abstract and not " +
				"part of another container",
		)
	}
	messages := make([]Message, 0, len(seqs))
	matches := make([]xtceMatch, 0, len(seqs))
	budget := xtceMaxEntries
	for _, c := range seqs {
		name := c.def.Name
		if names[name] > 1 {
			name = strings.TrimPrefix(c.path, "/")
		}
		m, match, err := xtceMessage(c, name, &budget)
		if err != nil {
			return nil, err
		}
		messages = append(messages, m)
		matches = append(matches, match)
	}
	if err := checkXTCEMatches(seqs, matches); err != nil {
		return nil, err
	}
	return messages, nil
}

// xtceMatch is the restriction that a message keeps as its identifier.
type xtceMatch struct {
	param *xtceParam
	id    FieldIdentifier
	// bits and raw are the bits of the message that the identifier reads and the
	// value it matches there, as the claims of Check compare them.
	bits BitRange
	raw  uint64
	// dropped is true when a container further up the base chain also has a
	// restriction, which the identifier leaves out.
	dropped bool
}

// checkXTCEMatches refuses messages that a packet could match more than one of because
// their identifiers leave out a restriction. An ICD message matches one field, so when
// any message drops a restriction, every message with an identifier must match the
// same bits, each with its own value.
func checkXTCEMatches(seqs []*xtceSeq, matches []xtceMatch) error {
	if !slices.ContainsFunc(matches, func(m xtceMatch) bool { return m.dropped }) {
		return nil
	}
	first := -1
	values := make(map[uint64]int)
	for i, m := range matches {
		if m.param == nil {
			continue
		}
		if first < 0 {
			first = i
		}
		if m.bits != matches[first].bits {
			return dataErrorf(
				"%s and %s are matched by different bits (parameters %s and %s) while "+
					"a base container restriction is left out, so a packet could match "+
					"both: an ICD message matches one field",
				seqs[first].path,
				seqs[i].path,
				matches[first].param.name,
				m.param.name,
			)
		}
		if j, ok := values[m.raw]; ok {
			return dataErrorf(
				"%s and %s both match %s on the same value, and only a base container "+
					"restriction that the ICD leaves out tells them apart",
				seqs[j].path,
				seqs[i].path,
				m.param.name,
			)
		}
		values[m.raw] = i
	}
	return nil
}

// xtcePlaced is a field of a message and the parameter type it came from.
type xtcePlaced struct {
	field BinaryField
	typ   *xtceType
}

// xtceLayout collects the fields of one message as its containers are laid out.
type xtceLayout struct {
	// path names the message's container in errors.
	path    string
	fields  []BinaryField
	byParam map[*xtceParam]xtcePlaced
	names   set.Set[string]
	// cursor is the bit after the last entry laid out.
	cursor int
	// end is the bit after the last bit that a field holds.
	end      int
	visiting set.Set[*xtceSeq]
	// budget is the number of entries that the import can still lay out.
	budget *int
}

func xtceMessage(c *xtceSeq, name string, budget *int) (Message, xtceMatch, error) {
	l := &xtceLayout{
		budget:   budget,
		path:     c.path,
		byParam:  make(map[*xtceParam]xtcePlaced),
		names:    make(set.Set[string]),
		visiting: make(set.Set[*xtceSeq]),
	}
	if err := l.addContainer(c, 0); err != nil {
		return Message{}, xtceMatch{}, err
	}
	match, err := l.identifier(c)
	if err != nil {
		return Message{}, xtceMatch{}, err
	}
	p := BinaryPayload{Length: new(uint16((l.end + 7) / 8)), Fields: l.fields}
	if match.param != nil {
		p.Identifier = &Identifier{Variant: match.id}
		if match.bits, match.raw, err = IdentifierBits(match.id, p); err != nil {
			return Message{}, xtceMatch{}, dataErrorf(
				"%s: the restriction on parameter %s: %s",
				l.path,
				match.param.name,
				err.Error(),
			)
		}
	}
	return Message{
		Key:     uuid.New(),
		Name:    name,
		Payload: Payload{Variant: p},
	}, match, nil
}

// spend takes one unit of layout work from the budget of the import.
func (l *xtceLayout) spend() error {
	if *l.budget--; *l.budget < 0 {
		return dataErrorf(
			"%s: the document lays out more than %d entries and containers",
			l.path,
			xtceMaxEntries,
		)
	}
	return nil
}

func (l *xtceLayout) unsupported(format string, args ...any) error {
	return dataErrorf("%s: %s is not supported", l.path, fmt.Sprintf(format, args...))
}

// addContainer lays out the entries of c, after those of its base containers, with
// its first bit at start.
func (l *xtceLayout) addContainer(c *xtceSeq, start int) error {
	if l.visiting.Contains(c) {
		return dataErrorf("%s extends or includes itself", c.path)
	}
	if err := l.spend(); err != nil {
		return err
	}
	l.visiting.Add(c)
	defer l.visiting.Remove(c)
	if c.def.BinaryEncoding != nil {
		return l.unsupported("the BinaryEncoding of container %s", c.path)
	}
	if c.base != nil {
		if err := l.addContainer(c.base, start); err != nil {
			return err
		}
	}
	for i, e := range c.def.EntryList.Entries {
		if err := l.spend(); err != nil {
			return err
		}
		kind := e.XMLName.Local
		if e.Repeat != nil {
			return l.unsupported("the RepeatEntry of a %s in %s", kind, c.path)
		}
		if e.Include != nil {
			return l.unsupported("the IncludeCondition of a %s in %s", kind, c.path)
		}
		pos, err := l.position(c, e, start)
		if err != nil {
			return err
		}
		switch kind {
		case "ParameterRefEntry":
			if err = l.addParameter(c.refs[i].param, pos); err != nil {
				return err
			}
		case "ContainerRefEntry":
			l.cursor = pos
			if err = l.addContainer(c.refs[i].container, pos); err != nil {
				return err
			}
		default:
			return l.unsupported("%s in %s", kind, c.path)
		}
	}
	return nil
}

// position returns the first bit of the entry e of c, whose first bit is start.
func (l *xtceLayout) position(c *xtceSeq, e xtceEntry, start int) (int, error) {
	loc := e.Location
	if loc == nil {
		return l.cursor, nil
	}
	if loc.Fixed == nil {
		return 0, l.unsupported(
			"a LocationInContainerInBits in %s that is not a FixedValue", c.path,
		)
	}
	v, err := strconv.ParseInt(strings.TrimSpace(*loc.Fixed), 10, 32)
	if err != nil {
		return 0, dataErrorf(
			"%s: invalid LocationInContainerInBits %q", c.path, *loc.Fixed,
		)
	}
	var pos int
	switch ref := strings.TrimSpace(loc.Reference); ref {
	case "", "previousEntry":
		pos = l.cursor + int(v)
	case "containerStart":
		pos = start + int(v)
	default:
		return 0, l.unsupported("a referenceLocation of %s in %s", ref, c.path)
	}
	if pos < 0 {
		return 0, dataErrorf("%s: an entry starts before its container", c.path)
	}
	return pos, nil
}

// addParameter adds the field of p with its first bit at pos.
func (l *xtceLayout) addParameter(p *xtceParam, pos int) error {
	if l.names.Contains(p.name) {
		return dataErrorf("%s holds more than one parameter named %s", l.path, p.name)
	}
	if p.typ == nil {
		t, ok := lookup(p.scope, p.typeRef, typesOf)
		if !ok {
			return dataErrorf(
				"%s: parameter %s: type %q does not exist", l.path, p.name, p.typeRef,
			)
		}
		p.typ = t
	}
	t := p.typ
	base, little, err := l.baseField(p, t)
	if err != nil {
		return err
	}
	size := int(base.BitLength)
	if pos+size > xtceMaxBits {
		return dataErrorf(
			"%s: parameter %s ends past the %d bits that a message can hold",
			l.path,
			p.name,
			xtceMaxBits,
		)
	}
	if base.StartBit, base.ByteOrder, err = l.startBit(
		p,
		pos,
		size,
		little,
	); err != nil {
		return err
	}
	var f BinaryField
	switch {
	case t.Float != nil:
		f = BinaryField{Variant: FloatBinaryField{BinaryBaseField: base}}
	case xtceSigned(t.Integer.Encoding):
		f = BinaryField{Variant: IntegerBinaryField{BinaryBaseField: base}}
	default:
		f = BinaryField{Variant: UnsignedBinaryField{BinaryBaseField: base}}
	}
	l.fields = append(l.fields, f)
	l.byParam[p] = xtcePlaced{field: f, typ: t}
	l.names.Add(p.name)
	l.cursor = pos + size
	l.end = max(l.end, l.cursor)
	return nil
}

// startBit returns the start bit and byte order of a field of size bits whose first
// bit, counted from the most significant bit of byte 0, is pos. A field that lies in
// one byte reads the same in either byte order.
func (l *xtceLayout) startBit(
	p *xtceParam,
	pos, size int,
	little bool,
) (uint16, ByteOrder, error) {
	if !little || pos/8 == (pos+size-1)/8 {
		return uint16(pos/8*8 + 7 - pos%8), ByteOrderBigEndian, nil
	}
	if pos%8 != 0 || size%8 != 0 {
		return 0, "", l.unsupported(
			"parameter %s: a leastSignificantByteFirst value that does not start and "+
				"end on a byte boundary",
			p.name,
		)
	}
	return uint16(pos), ByteOrderLittleEndian, nil
}

// baseField returns the parts of the field of p, of type t, that its type sets, and
// whether its bytes are least significant first.
func (l *xtceLayout) baseField(
	p *xtceParam,
	t *xtceType,
) (BinaryBaseField, bool, error) {
	unsupported := func(format string, args ...any) error {
		return l.unsupported("parameter %s: %s", p.name, fmt.Sprintf(format, args...))
	}
	enc, err := l.encodingOf(p, t)
	if err != nil {
		return BinaryBaseField{}, false, err
	}
	size, err := xtceSize(enc, t.Float != nil)
	if err != nil {
		return BinaryBaseField{}, false, unsupported("%s", err.Error())
	}
	little, err := xtceByteOrder(enc)
	if err != nil {
		return BinaryBaseField{}, false, unsupported("%s", err.Error())
	}
	if enc.ContextCalibrators != nil {
		return BinaryBaseField{}, false, unsupported("ContextCalibratorList")
	}
	base := BinaryBaseField{
		Key:       uuid.New(),
		Name:      p.name,
		Scale:     1,
		BitLength: size,
		Units:     xtceUnits(t.Units),
	}
	if enc.Calibrator != nil {
		if kind := t.XMLName.Local; kind != "IntegerParameterType" &&
			kind != "FloatParameterType" {
			return BinaryBaseField{}, false, unsupported(
				"the DefaultCalibrator of %s %s",
				kind,
				t.Name,
			)
		}
		if base.Scale, base.Offset, err = xtceLinear(enc.Calibrator); err != nil {
			return BinaryBaseField{}, false, unsupported("%s", err.Error())
		}
	}
	if r := t.ValidRange; r != nil {
		if strings.TrimSpace(r.MinExclusive) != "" {
			return BinaryBaseField{}, false, unsupported("the ValidRange minExclusive")
		}
		if strings.TrimSpace(r.MaxExclusive) != "" {
			return BinaryBaseField{}, false, unsupported("the ValidRange maxExclusive")
		}
	}
	if base.Min, base.Max, err = xtceBounds(
		t.ValidRange,
		base.Scale,
		base.Offset,
	); err != nil {
		return BinaryBaseField{}, false, dataErrorf(
			"%s: parameter %s: %s", l.path, p.name, err.Error(),
		)
	}
	return base, little, nil
}

// encodingOf returns the integer or float encoding of t, the type of p.
func (l *xtceLayout) encodingOf(p *xtceParam, t *xtceType) (*xtceEncoding, error) {
	unsupported := func(format string, args ...any) error {
		return l.unsupported("parameter %s: %s", p.name, fmt.Sprintf(format, args...))
	}
	switch kind := t.XMLName.Local; kind {
	case "IntegerParameterType", "FloatParameterType":
	case "BooleanParameterType", "EnumeratedParameterType":
		if t.Integer == nil {
			return nil, unsupported("%s %s with no IntegerDataEncoding", kind, t.Name)
		}
	default:
		return nil, unsupported("%s", kind)
	}
	switch {
	case t.BaseType != "":
		return nil, unsupported("the baseType of type %s", t.Name)
	case t.Integer != nil && t.Float != nil:
		return nil, dataErrorf(
			"%s: parameter %s: type %s has more than one data encoding",
			l.path,
			p.name,
			t.Name,
		)
	case t.Integer != nil:
		return t.Integer, nil
	case t.Float != nil:
		return t.Float, nil
	case t.Binary != nil:
		return nil, unsupported("BinaryDataEncoding")
	case t.String != nil:
		return nil, unsupported("StringDataEncoding")
	}
	return nil, dataErrorf(
		"%s: parameter %s: type %s has no data encoding", l.path, p.name, t.Name,
	)
}

// xtceSize returns the size in bits of an integer or a float encoding, or an error
// that names an encoding the import does not read.
func xtceSize(enc *xtceEncoding, float bool) (uint8, error) {
	text, encoding := strings.TrimSpace(enc.SizeInBits), strings.TrimSpace(enc.Encoding)
	if float {
		if text == "" {
			text = "32"
		}
		switch encoding {
		case "", "IEEE754_1985", "IEEE754":
		default:
			return 0, errors.Newf("the float encoding %s", encoding)
		}
		if text == "64" {
			return 64, nil
		}
		if text != "32" {
			return 0, errors.Newf("a %s-bit float", text)
		}
		return 32, nil
	}
	if text == "" {
		text = "8"
	}
	switch encoding {
	case "", "unsigned", "twosComplement", "twosCompliment":
	default:
		return 0, errors.Newf("the integer encoding %s", encoding)
	}
	size, err := strconv.ParseUint(text, 10, 8)
	if err != nil || size < 1 || size > maxBitLength {
		return 0, errors.Newf("an integer of %s bits", text)
	}
	return uint8(size), nil
}

func xtceSigned(encoding string) bool {
	e := strings.TrimSpace(encoding)
	return e == "twosComplement" || e == "twosCompliment"
}

// xtceByteOrder reports whether enc stores its bytes least significant first.
func xtceByteOrder(enc *xtceEncoding) (bool, error) {
	if enc.ByteOrderList != nil {
		return false, errors.New("ByteOrderList")
	}
	switch o := strings.TrimSpace(enc.BitOrder); o {
	case "", "mostSignificantBitFirst":
	default:
		return false, errors.Newf("the bit order %s", o)
	}
	switch o := strings.TrimSpace(enc.ByteOrder); o {
	case "", "mostSignificantByteFirst":
		return false, nil
	case "leastSignificantByteFirst":
		return true, nil
	default:
		return false, errors.Newf("the byte order %s", o)
	}
}

// xtceLinear returns the scale and offset of a polynomial calibrator of degree one.
func xtceLinear(c *xtceCalibrator) (scale, offset float64, err error) {
	switch {
	case c.Spline != nil:
		return 0, 0, errors.New("SplineCalibrator")
	case c.Math != nil:
		return 0, 0, errors.New("MathOperationCalibrator")
	case c.Polynomial == nil:
		return 0, 0, errors.New("a DefaultCalibrator with no PolynomialCalibrator")
	}
	for _, term := range c.Polynomial.Terms {
		coefficient, err := strconv.ParseFloat(strings.TrimSpace(term.Coefficient), 64)
		if err != nil || math.IsInf(coefficient, 0) || math.IsNaN(coefficient) {
			return 0, 0, errors.Newf("the coefficient %q", term.Coefficient)
		}
		exponent, err := strconv.ParseUint(strings.TrimSpace(term.Exponent), 10, 64)
		if err != nil {
			return 0, 0, errors.Newf("the exponent %q", term.Exponent)
		}
		switch {
		case exponent == 0:
			offset += coefficient
		case exponent == 1:
			scale += coefficient
		case coefficient != 0:
			return 0, 0, errors.New("a PolynomialCalibrator of degree 2 or more")
		}
	}
	if scale == 0 {
		return 0, 0, errors.New("a PolynomialCalibrator with no linear term")
	}
	return scale, offset, nil
}

// xtceUnits joins the text of the calibrated units of a type.
func xtceUnits(units []xtceUnit) string {
	texts := make([]string, 0, len(units))
	for _, u := range units {
		form := strings.TrimSpace(u.Form)
		text := strings.TrimSpace(u.Text)
		if text != "" && (form == "" || form == "calibrated") {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, " ")
}

// xtceBounds returns the decoded bounds of the inclusive valid range r. A range of raw
// values is scaled into decoded values.
func xtceBounds(r *xtceRange, scale, offset float64) (lo, hi *float64, err error) {
	if r == nil {
		return nil, nil, nil
	}
	parse := func(name, text string) (*float64, error) {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, nil
		}
		v, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
			return nil, errors.Newf("invalid ValidRange %s %q", name, text)
		}
		return &v, nil
	}
	if lo, err = parse("minInclusive", r.MinInclusive); err != nil {
		return nil, nil, err
	}
	if hi, err = parse("maxInclusive", r.MaxInclusive); err != nil {
		return nil, nil, err
	}
	if !xtceFalse(r.AppliesToCalibrated) {
		return lo, hi, nil
	}
	decode := func(v *float64) *float64 {
		if v == nil {
			return nil
		}
		return new(*v*scale + offset)
	}
	lo, hi = decode(lo), decode(hi)
	if scale < 0 {
		lo, hi = hi, lo
	}
	return lo, hi, nil
}

// identifier returns the identifier of the message of c: the one equality comparison
// of the restriction nearest to c in its chain of base containers. It returns a match
// with no parameter when no container in the chain has a restriction.
func (l *xtceLayout) identifier(c *xtceSeq) (xtceMatch, error) {
	for s := c; s.base != nil; s = s.base {
		r := s.def.Base.Restriction
		if r == nil {
			continue
		}
		match, err := l.match(s, r)
		if err != nil {
			return xtceMatch{}, err
		}
		for a := s.base; a != nil && !match.dropped; a = a.base {
			match.dropped = a.def.Base != nil && a.def.Base.Restriction != nil
		}
		return match, nil
	}
	return xtceMatch{}, nil
}

// comparison returns the one comparison of the restriction r of s.
func (l *xtceLayout) comparison(s *xtceSeq, r *xtceCriteria) (xtceComparison, error) {
	switch {
	case r.Comparison != nil:
		return *r.Comparison, nil
	case r.List != nil && len(r.List.Comparisons) == 1:
		return r.List.Comparisons[0], nil
	case r.List != nil:
		return xtceComparison{}, l.unsupported(
			"the restriction of %s, a ComparisonList with %d comparisons, as an ICD "+
				"message matches one field",
			s.path,
			len(r.List.Comparisons),
		)
	case r.Boolean != nil:
		return xtceComparison{}, l.unsupported(
			"the BooleanExpression restriction of %s",
			s.path,
		)
	case r.Custom != nil:
		return xtceComparison{}, l.unsupported(
			"the CustomAlgorithm restriction of %s",
			s.path,
		)
	case r.Next != nil:
		return xtceComparison{}, l.unsupported(
			"the NextContainer restriction of %s",
			s.path,
		)
	default:
		return xtceComparison{}, dataErrorf(
			"%s: the restriction of %s is empty",
			l.path,
			s.path,
		)
	}
}

func (l *xtceLayout) match(
	s *xtceSeq,
	r *xtceCriteria,
) (xtceMatch, error) {
	cmp, err := l.comparison(s, r)
	if err != nil {
		return xtceMatch{}, err
	}
	if op := strings.TrimSpace(cmp.Operator); op != "" && op != "==" {
		return xtceMatch{}, l.unsupported("the comparison operator %s", op)
	}
	if i := strings.TrimSpace(cmp.Instance); i != "" && i != "0" {
		return xtceMatch{}, l.unsupported("a comparison of instance %s", i)
	}
	p, ok := lookup(s.scope, cmp.ParameterRef, parametersOf)
	if !ok {
		return xtceMatch{}, dataErrorf(
			"%s: parameter %q does not exist", s.path, cmp.ParameterRef,
		)
	}
	placed, ok := l.byParam[p]
	if !ok {
		return xtceMatch{}, dataErrorf(
			"%s: the restriction compares parameter %s, which the message does not "+
				"hold",
			l.path,
			p.name,
		)
	}
	value, err := xtceRawValue(placed, cmp)
	if err != nil {
		return xtceMatch{}, dataErrorf(
			"%s: the restriction on parameter %s: %s", l.path, p.name, err.Error(),
		)
	}
	return xtceMatch{
		param: p,
		id:    FieldIdentifier{Field: placed.field.Base().Key, Value: value},
	}, nil
}

// xtceRawValue returns the raw value that the comparison cmp tests the field of p for.
func xtceRawValue(p xtcePlaced, cmp xtceComparison) (RawValue, error) {
	if _, float := p.field.Variant.(FloatBinaryField); float {
		return RawValue{}, errors.New("a float field cannot be an identifier")
	}
	text := strings.TrimSpace(cmp.Value)
	var (
		raw xtceRaw
		err error
	)
	switch {
	case xtceFalse(cmp.UseCalibrated):
		raw, err = xtceInteger(text)
	case p.typ.XMLName.Local == "EnumeratedParameterType":
		raw, err = xtceEnumerationValue(p.typ, text)
	case p.typ.XMLName.Local == "BooleanParameterType":
		raw, err = xtceBooleanValue(p.typ, text)
	default:
		raw, err = xtceUncalibrate(p.field.Base(), text)
	}
	if err != nil {
		return RawValue{}, err
	}
	var v RawValue
	if _, signed := p.field.Variant.(IntegerBinaryField); signed {
		var i int64
		switch {
		case raw.magnitude <= math.MaxInt64:
			i = int64(raw.magnitude)
			if raw.negative {
				i = -i
			}
		case raw.negative && raw.magnitude == math.MaxInt64+1:
			i = math.MinInt64
		default:
			return RawValue{}, errors.Newf(
				"%s does not fit in %d bits", raw, p.field.Base().BitLength,
			)
		}
		v = RawValue{Variant: IntegerRawValue{Value: payload.Integer(i)}}
	} else {
		if raw.negative && raw.magnitude != 0 {
			return RawValue{}, errors.Newf("%s is negative", raw)
		}
		v = RawValue{Variant: UnsignedRawValue{Value: payload.Unsigned(raw.magnitude)}}
	}
	if _, fits := RawBits(p.field, v); !fits {
		return RawValue{}, errors.Newf(
			"%s does not fit in %d bits", raw, p.field.Base().BitLength,
		)
	}
	return v, nil
}

// xtceRaw is an integer from the smallest int64 to the largest uint64.
type xtceRaw struct {
	magnitude uint64
	negative  bool
}

func (r xtceRaw) String() string {
	s := strconv.FormatUint(r.magnitude, 10)
	if r.negative && r.magnitude != 0 {
		return "-" + s
	}
	return s
}

// xtceInteger parses an XTCE integer: decimal, or hexadecimal, octal, or binary after
// a 0x, 0o, or 0b prefix.
func xtceInteger(text string) (xtceRaw, error) {
	digits, negative := strings.CutPrefix(text, "-")
	base := 10
	if len(digits) > 2 && digits[0] == '0' {
		switch digits[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 10 {
			digits = digits[2:]
		}
	}
	v, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return xtceRaw{}, errors.Newf("invalid integer %q", text)
	}
	return xtceRaw{magnitude: v, negative: negative}, nil
}

func xtceEnumerationValue(t *xtceType, label string) (xtceRaw, error) {
	for _, e := range t.Enumerations {
		if e.Label != label {
			continue
		}
		v, err := xtceInteger(strings.TrimSpace(e.Value))
		if err != nil {
			return xtceRaw{}, err
		}
		if m := strings.TrimSpace(
			e.MaxValue,
		); m != "" &&
			m != strings.TrimSpace(e.Value) {
			return xtceRaw{}, errors.Newf(
				"label %q stands for a range of values",
				label,
			)
		}
		return v, nil
	}
	return xtceRaw{}, errors.Newf("%q is not a label of type %s", label, t.Name)
}

func xtceBooleanValue(t *xtceType, text string) (xtceRaw, error) {
	one, zero := "True", "False"
	if t.OneString != nil {
		one = *t.OneString
	}
	if t.ZeroString != nil {
		zero = *t.ZeroString
	}
	switch text {
	case "true", "1", one:
		return xtceRaw{magnitude: 1}, nil
	case "false", "0", zero:
		return xtceRaw{}, nil
	}
	return xtceRaw{}, errors.Newf("%q is not a boolean value of type %s", text, t.Name)
}

// xtceUncalibrate returns the raw value that the field f decodes to the calibrated
// value text.
func xtceUncalibrate(f BinaryBaseField, text string) (xtceRaw, error) {
	if v, err := xtceInteger(text); err == nil && f.Scale == 1 && f.Offset == 0 {
		return v, nil
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return xtceRaw{}, errors.Newf("invalid number %q", text)
	}
	raw := math.Round((v - f.Offset) / f.Scale)
	// The tolerance covers the rounding of the decimal value and of the calibrator.
	tolerance := 1e-9 * max(math.Abs(v), math.Abs(f.Scale), math.Abs(f.Offset))
	if math.Abs(raw) > 1<<62 || math.Abs(raw*f.Scale+f.Offset-v) > tolerance {
		return xtceRaw{}, errors.Newf("no raw value decodes to %s", text)
	}
	return xtceRaw{magnitude: uint64(math.Abs(raw)), negative: raw < 0}, nil
}

// xtceTrue and xtceFalse read an xs:boolean attribute.
func xtceTrue(v string) bool {
	v = strings.TrimSpace(v)
	return v == "true" || v == "1"
}

func xtceFalse(v string) bool {
	v = strings.TrimSpace(v)
	return v == "false" || v == "0"
}
