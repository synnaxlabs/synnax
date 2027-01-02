// Copyright 2019 Einride AB. Modified by Synnax Labs, Inc.
//
// Use of this source code is governed by the MIT license in the LICENSE file in this
// directory.

// Package dbc parses Vector DBC files into their definitions. It derives from
// go.einride.tech/can/pkg/dbc v0.17.0, adds extended multiplexing, and skips an unknown
// definition without skipping the line after it.
package dbc

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/scanner"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// defaultScannerMode skips comments. The format has none, but some tools write // line
// comments.
const defaultScannerMode = scanner.ScanIdents |
	scanner.ScanFloats |
	scanner.ScanComments |
	scanner.SkipComments

const (
	defaultWhitespace  = scanner.GoWhitespace
	significantNewline = defaultWhitespace & ^uint64(1<<'\n')
)

// Parse returns the definitions of a DBC file in file order. A definition it does not
// know becomes an UnknownDef that spans the rest of its line. Data that is not UTF-8 is
// read as Windows-1252, which most tools write. It returns an *Error when the file does
// not parse.
func Parse(data []byte) (defs []Def, err error) {
	if !utf8.Valid(data) {
		data = fromWindows1252(data)
	}
	p := newParser(data)
	defer func() {
		if r := recover(); r != nil {
			perr, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			defs, err = nil, perr
		}
	}()
	p.parse()
	return p.defs, nil
}

func fromWindows1252(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for _, b := range data {
		out = utf8.AppendRune(out, charmap.Windows1252.DecodeByte(b))
	}
	return out
}

type token struct {
	typ rune
	pos scanner.Position
	txt string
}

type parser struct {
	sc           scanner.Scanner
	curr         token
	lookahead    token
	hasLookahead bool
	defs         []Def
}

func newParser(data []byte) *parser {
	p := &parser{}
	p.sc.Init(bytes.NewReader(data))
	p.sc.Mode = defaultScannerMode
	p.sc.Whitespace = defaultWhitespace
	p.sc.Error = func(sc *scanner.Scanner, msg string) {
		// A DBC number never holds an underscore, so this is a name that starts with
		// a digit.
		if msg == "'_' must separate successive digits" {
			p.failf(sc.Position, "a name must start with a letter or an underscore")
		}
		p.failf(sc.Pos(), "%s", msg)
	}
	return p
}

func (p *parser) parse() {
	for p.peekToken().typ != scanner.EOF {
		def := newDef(p.peekKeyword())
		def.parseFrom(p)
		p.defs = append(p.defs, def)
	}
}

// newDef returns an empty definition of the kind that keyword starts. An unknown
// keyword starts an UnknownDef.
func newDef(keyword Keyword) Def {
	switch keyword {
	case KeywordVersion:
		return &VersionDef{}
	case KeywordBitTiming:
		return &BitTimingDef{}
	case KeywordNewSymbols:
		return &NewSymbolsDef{}
	case KeywordNodes:
		return &NodesDef{}
	case KeywordMessage:
		return &MessageDef{}
	case KeywordSignal:
		return &SignalDef{}
	case KeywordEnvironmentVariable:
		return &EnvironmentVariableDef{}
	case KeywordComment:
		return &CommentDef{}
	case KeywordAttribute:
		return &AttributeDef{}
	case KeywordAttributeDefault:
		return &AttributeDefaultValueDef{}
	case KeywordAttributeValue:
		return &AttributeValueForObjectDef{}
	case KeywordValueDescriptions:
		return &ValueDescriptionsDef{}
	case KeywordValueTable:
		return &ValueTableDef{}
	case KeywordSignalValueType:
		return &SignalValueTypeDef{}
	case KeywordMessageTransmitters:
		return &MessageTransmittersDef{}
	case KeywordEnvironmentVariableData:
		return &EnvironmentVariableDataDef{}
	case KeywordMultiplexedValues:
		return &MultiplexedValuesDef{}
	default:
		return &UnknownDef{}
	}
}

func (p *parser) failf(pos scanner.Position, format string, a ...any) {
	panic(&Error{Pos: pos, Reason: fmt.Sprintf(format, a...)})
}

func (p *parser) useWhitespace(whitespace uint64) {
	p.sc.Whitespace = whitespace
}

func (p *parser) nextRune() rune {
	if p.hasLookahead {
		if utf8.RuneCountInString(p.lookahead.txt) > 1 {
			p.failf(
				p.lookahead.pos,
				"cannot get next rune when lookahead contains a token",
			)
		}
		p.hasLookahead = false
		r, _ := utf8.DecodeRuneInString(p.lookahead.txt)
		return r
	}
	return p.sc.Next()
}

func (p *parser) peekRune() rune {
	if p.hasLookahead {
		if utf8.RuneCountInString(p.lookahead.txt) > 1 {
			p.failf(
				p.lookahead.pos,
				"cannot peek next rune when lookahead contains a token",
			)
		}
		r, _ := utf8.DecodeRuneInString(p.lookahead.txt)
		return r
	}
	return p.sc.Peek()
}

// discardLine drops the peeked token and consumes the runes up to and including the
// next newline. It reads runes, not tokens, since 08 does not scan and /* spans lines.
func (p *parser) discardLine() {
	p.hasLookahead = false
	for r := p.sc.Next(); r != '\n' && r != scanner.EOF; r = p.sc.Next() {
	}
}

func (p *parser) nextToken() token {
	if p.hasLookahead {
		p.hasLookahead = false
		p.curr = p.lookahead
		return p.lookahead
	}
	p.curr = token{typ: p.sc.Scan(), pos: p.sc.Position, txt: p.sc.TokenText()}
	return p.curr
}

func (p *parser) peekToken() token {
	if p.hasLookahead {
		return p.lookahead
	}
	p.hasLookahead = true
	p.lookahead = token{typ: p.sc.Scan(), pos: p.sc.Position, txt: p.sc.TokenText()}
	return p.lookahead
}

// string parses a string that may contain newlines.
func (p *parser) string() string {
	tok := p.nextToken()
	if tok.typ != '"' {
		p.failf(tok.pos, "expected a string")
	}
	var b strings.Builder
	for {
		switch r := p.nextRune(); r {
		case scanner.EOF:
			p.failf(tok.pos, "unterminated string")
		case '"':
			return b.String()
		case '\n':
			b.WriteRune(' ')
		case '\\':
			if p.peekRune() == '"' {
				_ = p.nextRune()
				b.WriteString(`\"`)
				continue
			}
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
}

func (p *parser) identifier() Identifier {
	tok := p.nextToken()
	switch tok.typ {
	case scanner.Ident:
	case scanner.Int, scanner.Float:
		p.failf(tok.pos, "a name must start with a letter or an underscore")
	default:
		p.failf(tok.pos, "expected a name")
	}
	id := Identifier(tok.txt)
	if err := id.validate(); err != nil {
		p.failf(tok.pos, "%s", err)
	}
	return id
}

func (p *parser) keyword(kw Keyword) token {
	if p.peekKeyword() != kw {
		p.failf(p.peekToken().pos, "expected keyword: %v", kw)
	}
	return p.nextToken()
}

func (p *parser) peekKeyword() Keyword {
	tok := p.peekToken()
	if tok.typ != scanner.Ident {
		p.failf(tok.pos, "expected a keyword")
	}
	return Keyword(tok.txt)
}

func (p *parser) token(typ rune) {
	if tok := p.nextToken(); tok.typ != typ {
		p.failf(
			tok.pos,
			"expected token: %v, found: %v (%v)",
			scanner.TokenString(typ),
			scanner.TokenString(tok.typ),
			tok.txt,
		)
	}
}

func (p *parser) optionalToken(typ rune) {
	if p.peekToken().typ == typ {
		p.token(typ)
	}
}

// enumValue parses an enum attribute value given as a string or, as some files do, as
// an index into values.
func (p *parser) enumValue(values []string) string {
	tok := p.peekToken()
	if tok.typ == scanner.Int {
		i := p.uint()
		if i >= uint64(len(values)) {
			p.failf(tok.pos, "enum index out of bounds")
		}
		return values[i]
	}
	return p.string()
}

func (p *parser) float() float64 {
	isNegative := p.sign()
	tok := p.nextToken()
	if tok.typ != scanner.Int && tok.typ != scanner.Float {
		p.failf(tok.pos, "expected int or float")
	}
	f, err := strconv.ParseFloat(tok.txt, 64)
	if err != nil {
		p.failf(tok.pos, "invalid float")
	}
	if isNegative {
		f *= -1
	}
	return f
}

func (p *parser) int() int64 {
	isNegative := p.sign()
	tok := p.nextToken()
	if tok.typ != scanner.Int && tok.typ != scanner.Float {
		p.failf(tok.pos, "expected int or float")
	}
	f, err := strconv.ParseFloat(tok.txt, 64)
	if err != nil {
		p.failf(tok.pos, "invalid int")
	}
	i := int64(f)
	if f > math.MaxInt64 {
		i = math.MaxInt64
	} else if f < math.MinInt64 {
		i = math.MinInt64
	}
	if isNegative {
		i *= -1
	}
	return i
}

// sign reads an optional sign and reports whether it is a minus.
func (p *parser) sign() bool {
	switch p.peekToken().typ {
	case '-':
		p.token('-')
		return true
	case '+':
		p.token('+')
	}
	return false
}

// valueDescriptions reads value descriptions up to the ';' that closes the definition
// that starts at pos with kw.
func (p *parser) valueDescriptions(
	pos scanner.Position,
	kw Keyword,
) []ValueDescriptionDef {
	var descs []ValueDescriptionDef
	for p.peekToken().typ != ';' {
		// A value never starts with a name, so the next definition has begun.
		if typ := p.peekToken().typ; typ == scanner.Ident || typ == scanner.EOF {
			p.failf(pos, "%s has no closing ';'", kw)
		}
		var desc ValueDescriptionDef
		desc.parseFrom(p)
		descs = append(descs, desc)
	}
	p.token(';')
	return descs
}

func (p *parser) uint() uint64 {
	tok := p.nextToken()
	if tok.typ != scanner.Int {
		p.failf(tok.pos, "expected int")
	}
	i, err := strconv.ParseUint(tok.txt, 10, 64)
	if err != nil {
		p.failf(tok.pos, "invalid uint")
	}
	return i
}

func (p *parser) intInRange(rangeMin, rangeMax int) int {
	isNegative := false
	if p.peekToken().typ == '-' {
		p.token('-')
		isNegative = true
	}
	tok := p.nextToken()
	i, err := strconv.Atoi(tok.txt)
	if err != nil {
		p.failf(tok.pos, "invalid int")
	}
	if isNegative {
		i *= -1
	}
	if i < rangeMin || i > rangeMax {
		p.failf(tok.pos, "invalid value")
	}
	return i
}

func (p *parser) optionalUint() uint64 {
	if p.peekToken().typ != scanner.Int {
		return 0
	}
	return p.uint()
}

func (p *parser) anyOf(tokenTypes ...rune) rune {
	tok := p.nextToken()
	if slices.Contains(tokenTypes, tok.typ) {
		return tok.typ
	}
	p.failf(tok.pos, "unexpected token")
	return 0
}

func (p *parser) optionalObjectType() ObjectType {
	tok := p.peekToken()
	if tok.typ != scanner.Ident {
		return ObjectTypeUnspecified
	}
	objectType := ObjectType(p.identifier())
	if err := objectType.validate(); err != nil {
		p.failf(tok.pos, "%s", err)
	}
	return objectType
}

func (p *parser) messageID() MessageID {
	tok := p.peekToken()
	u := p.uint()
	if u <= math.MaxUint32 {
		return MessageID(u)
	}
	p.failf(tok.pos, "invalid message ID: %v", u)
	return 0
}

func (p *parser) signalValueType() SignalValueType {
	tok := p.peekToken()
	signalValueType := SignalValueType(p.uint())
	if err := signalValueType.validate(); err != nil {
		p.failf(tok.pos, "%s", err)
	}
	return signalValueType
}

func (p *parser) environmentVariableType() EnvironmentVariableType {
	tok := p.peekToken()
	environmentVariableType := EnvironmentVariableType(p.uint())
	if err := environmentVariableType.validate(); err != nil {
		p.failf(tok.pos, "%s", err)
	}
	return environmentVariableType
}

func (p *parser) attributeValueType() AttributeValueType {
	tok := p.peekToken()
	attributeValueType := AttributeValueType(p.identifier())
	if err := attributeValueType.validate(); err != nil {
		p.failf(tok.pos, "%s", err)
	}
	return attributeValueType
}

func (p *parser) accessType() AccessType {
	tok := p.peekToken()
	accessType := AccessType(p.identifier())
	if err := accessType.validate(); err != nil {
		p.failf(tok.pos, "invalid access type")
	}
	return accessType
}
