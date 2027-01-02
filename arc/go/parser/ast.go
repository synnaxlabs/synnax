// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser

import (
	"fmt"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/text/unicode/norm"
)

// IsLiteral checks if an expression is a single literal value (optionally negated)
// with no other operators.
func IsLiteral(expr IExpressionContext) bool {
	return isLiteral(expr.LogicalOrExpression())
}

// IsNegatedLiteral returns true if the expression is a negated literal (e.g. -3h).
func IsNegatedLiteral(expr IExpressionContext) bool {
	return isNegatedLiteral(expr.LogicalOrExpression())
}

func isNegatedLiteral(node antlr.ParserRuleContext) bool {
	if node == nil {
		return false
	}
	switch ctx := node.(type) {
	case ILogicalOrExpressionContext:
		ands := ctx.AllLogicalAndExpression()
		return len(ands) == 1 && isNegatedLiteral(ands[0])
	case ILogicalAndExpressionContext:
		eqs := ctx.AllEqualityExpression()
		return len(eqs) == 1 && isNegatedLiteral(eqs[0])
	case IEqualityExpressionContext:
		rels := ctx.AllRelationalExpression()
		return len(rels) == 1 && isNegatedLiteral(rels[0])
	case IRelationalExpressionContext:
		adds := ctx.AllAdditiveExpression()
		return len(adds) == 1 && isNegatedLiteral(adds[0])
	case IAdditiveExpressionContext:
		muls := ctx.AllMultiplicativeExpression()
		return len(muls) == 1 && isNegatedLiteral(muls[0])
	case IMultiplicativeExpressionContext:
		unaries := ctx.AllUnaryExpression()
		return len(unaries) == 1 && isNegatedLiteral(unaries[0])
	case IUnaryExpressionContext:
		return ctx.MINUS() != nil && ctx.UnaryExpression() != nil &&
			isLiteral(ctx.UnaryExpression())
	}
	return false
}

func isLiteral(node antlr.ParserRuleContext) bool {
	if node == nil {
		return false
	}
	switch ctx := node.(type) {
	case ILogicalOrExpressionContext:
		ands := ctx.AllLogicalAndExpression()
		return len(ands) == 1 && isLiteral(ands[0])
	case ILogicalAndExpressionContext:
		eqs := ctx.AllEqualityExpression()
		return len(eqs) == 1 && isLiteral(eqs[0])
	case IEqualityExpressionContext:
		rels := ctx.AllRelationalExpression()
		return len(rels) == 1 && isLiteral(rels[0])
	case IRelationalExpressionContext:
		adds := ctx.AllAdditiveExpression()
		return len(adds) == 1 && isLiteral(adds[0])
	case IAdditiveExpressionContext:
		muls := ctx.AllMultiplicativeExpression()
		return len(muls) == 1 && isLiteral(muls[0])
	case IMultiplicativeExpressionContext:
		unaries := ctx.AllUnaryExpression()
		return len(unaries) == 1 && isLiteral(unaries[0])
	case IUnaryExpressionContext:
		if ctx.MINUS() != nil && ctx.UnaryExpression() != nil {
			return isLiteral(ctx.UnaryExpression())
		}
		return ctx.UnaryExpression() == nil && isLiteral(ctx.PowerExpression())
	case IPowerExpressionContext:
		return ctx.CARET() == nil && isLiteral(ctx.PostfixExpression())
	case IPostfixExpressionContext:
		return len(ctx.AllIndexOrSlice()) == 0 &&
			len(ctx.AllFunctionCallSuffix()) == 0 &&
			isLiteral(ctx.PrimaryExpression())
	case IPrimaryExpressionContext:
		return ctx.Literal() != nil
	}
	return false
}

// GetLiteral extracts the literal node from a pure literal expression.
// Callers should first verify IsLiteral returns true.
func GetLiteral(expr IExpressionContext) ILiteralContext {
	return GetLiteralNode(expr.LogicalOrExpression())
}

// GetLiteralNode extracts the literal from any AST node type.
func GetLiteralNode(node antlr.ParserRuleContext) ILiteralContext {
	if node == nil {
		return nil
	}
	if primary, ok := node.(IPrimaryExpressionContext); ok {
		return primary.Literal()
	}
	if operand := literalOperand(node); operand != nil {
		return GetLiteralNode(operand)
	}
	return nil
}

// GetMultiplicative returns the multiplicative expression that node reduces to after
// removing parentheses and unary minus, or nil when node applies any other operator.
func GetMultiplicative(node antlr.ParserRuleContext) IMultiplicativeExpressionContext {
	for node != nil {
		if product, ok := node.(IMultiplicativeExpressionContext); ok &&
			len(product.AllUnaryExpression()) > 1 {
			return product
		}
		switch ctx := node.(type) {
		case IPrimaryExpressionContext:
			if ctx.LPAREN() == nil || ctx.Expression() == nil {
				return nil
			}
			node = ctx.Expression()
		default:
			node = literalOperand(node)
		}
	}
	return nil
}

// literalOperand returns the operand of node that can hold its literal: the only
// operand of a binary chain, the operand of a negation, or the wrapped expression.
// Returns nil when node applies any other operator.
func literalOperand(node antlr.ParserRuleContext) antlr.ParserRuleContext {
	switch ctx := node.(type) {
	case IExpressionContext:
		return ctx.LogicalOrExpression()
	case ILogicalOrExpressionContext:
		return soleOperand(ctx.AllLogicalAndExpression())
	case ILogicalAndExpressionContext:
		return soleOperand(ctx.AllEqualityExpression())
	case IEqualityExpressionContext:
		return soleOperand(ctx.AllRelationalExpression())
	case IRelationalExpressionContext:
		return soleOperand(ctx.AllAdditiveExpression())
	case IAdditiveExpressionContext:
		return soleOperand(ctx.AllMultiplicativeExpression())
	case IMultiplicativeExpressionContext:
		return soleOperand(ctx.AllUnaryExpression())
	case IUnaryExpressionContext:
		if ctx.MINUS() != nil && ctx.UnaryExpression() != nil {
			return ctx.UnaryExpression()
		}
		if ctx.UnaryExpression() == nil {
			return ctx.PowerExpression()
		}
	case IPowerExpressionContext:
		if ctx.CARET() == nil {
			return ctx.PostfixExpression()
		}
	case IPostfixExpressionContext:
		if len(ctx.AllIndexOrSlice()) == 0 && len(ctx.AllFunctionCallSuffix()) == 0 {
			return ctx.PrimaryExpression()
		}
	}
	return nil
}

func soleOperand[T antlr.ParserRuleContext](operands []T) antlr.ParserRuleContext {
	if len(operands) == 1 {
		return operands[0]
	}
	return nil
}

// StringTerminal returns the string literal terminal node for either
// STR_LITERAL or STR_LITERAL_MULTI form, or
// nil if the literal is not a string.
func StringTerminal(lit ILiteralContext) antlr.TerminalNode {
	if t := lit.STR_LITERAL(); t != nil {
		return t
	}
	if t := lit.STR_LITERAL_MULTI(); t != nil {
		return t
	}
	return nil
}

// IsNumericLiteral checks if an expression is a numeric literal (int or float),
// possibly with a unary minus. This is more permissive than IsLiteral for cases
// like [-1, -2.0] where we want to treat negated numbers as literals.
func IsNumericLiteral(expr IExpressionContext) bool {
	return isNumericLiteral(expr.LogicalOrExpression())
}

func isNumericLiteral(node antlr.ParserRuleContext) bool {
	if node == nil {
		return false
	}
	switch ctx := node.(type) {
	case ILogicalOrExpressionContext:
		ands := ctx.AllLogicalAndExpression()
		return len(ands) == 1 && isNumericLiteral(ands[0])
	case ILogicalAndExpressionContext:
		eqs := ctx.AllEqualityExpression()
		return len(eqs) == 1 && isNumericLiteral(eqs[0])
	case IEqualityExpressionContext:
		rels := ctx.AllRelationalExpression()
		return len(rels) == 1 && isNumericLiteral(rels[0])
	case IRelationalExpressionContext:
		adds := ctx.AllAdditiveExpression()
		return len(adds) == 1 && isNumericLiteral(adds[0])
	case IAdditiveExpressionContext:
		muls := ctx.AllMultiplicativeExpression()
		return len(muls) == 1 && isNumericLiteral(muls[0])
	case IMultiplicativeExpressionContext:
		unaries := ctx.AllUnaryExpression()
		return len(unaries) == 1 && isNumericLiteral(unaries[0])
	case IUnaryExpressionContext:
		if ctx.MINUS() != nil {
			return isNumericLiteral(ctx.UnaryExpression())
		}
		return ctx.UnaryExpression() == nil && isNumericLiteral(ctx.PowerExpression())
	case IPowerExpressionContext:
		return ctx.CARET() == nil && isNumericLiteral(ctx.PostfixExpression())
	case IPostfixExpressionContext:
		return len(ctx.AllIndexOrSlice()) == 0 &&
			len(ctx.AllFunctionCallSuffix()) == 0 &&
			isNumericLiteral(ctx.PrimaryExpression())
	case IPrimaryExpressionContext:
		if lit := ctx.Literal(); lit != nil {
			return lit.NumericLiteral() != nil
		}
		return false
	}
	return false
}

// ExpressionName returns the name expr reads when expr is a lone name, and the zero
// Name otherwise. A call or an index is not a lone name.
func ExpressionName(expr IExpressionContext) Name {
	postfix := getPostfixExpression(expr)
	if postfix == nil || len(postfix.AllFunctionCallSuffix()) > 0 ||
		len(postfix.AllIndexOrSlice()) > 0 || postfix.PrimaryExpression() == nil {
		return Name{}
	}
	return PrimaryName(postfix.PrimaryExpression())
}

// ExpressionCall returns the name and the call of an expr that is one call of a name.
func ExpressionCall(expr IExpressionContext) (Name, IFunctionCallSuffixContext) {
	postfix := getPostfixExpression(expr)
	if postfix == nil || len(postfix.AllFunctionCallSuffix()) != 1 ||
		len(postfix.AllIndexOrSlice()) > 0 || postfix.PrimaryExpression() == nil {
		return Name{}, nil
	}
	name := PrimaryName(postfix.PrimaryExpression())
	if name.Head == "" {
		return Name{}, nil
	}
	return name, postfix.FunctionCallSuffix(0)
}

// CollectNamedPrimaries returns the primary expressions in expr that read a name,
// bare or qualified, one per name, in source order. A format string in fmtStrings
// gives the names that its placeholders read.
func CollectNamedPrimaries(
	expr IExpressionContext,
	fmtStrings FmtStrings,
) []IPrimaryExpressionContext {
	var (
		primaries []IPrimaryExpressionContext
		seen      = make(set.Set[Name])
		walk      func(t antlr.Tree)
	)
	walk = func(t antlr.Tree) {
		if term, ok := t.(antlr.TerminalNode); ok {
			for _, seg := range fmtStrings[term] {
				if seg.Expr != nil {
					walk(seg.Expr)
				}
			}
			return
		}
		if pe, ok := t.(IPrimaryExpressionContext); ok {
			name := PrimaryName(pe)
			// The place of a name in the source does not make it another name.
			name.stop = nil
			if name.Head != "" && !seen.Contains(name) {
				seen.Add(name)
				primaries = append(primaries, pe)
			}
		}
		for i := range t.GetChildCount() {
			walk(t.GetChild(i))
		}
	}
	walk(expr)
	return primaries
}

// Unparen returns the expression in the parentheses that wrap all of expr, or expr.
func Unparen(expr IExpressionContext) IExpressionContext {
	for {
		postfix := getPostfixExpression(expr)
		if postfix == nil || postfix.GetChildCount() != 1 {
			return expr
		}
		primary := postfix.PrimaryExpression()
		if primary == nil || primary.LPAREN() == nil || primary.Expression() == nil {
			return expr
		}
		expr = primary.Expression()
	}
}

// StructValueOf returns the struct value that is the whole of expr, or nil.
func StructValueOf(expr IExpressionContext) IStructValueContext {
	postfix := getPostfixExpression(Unparen(expr))
	if postfix == nil || postfix.GetChildCount() != 1 ||
		postfix.PrimaryExpression() == nil {
		return nil
	}
	return postfix.PrimaryExpression().StructValue()
}

// GetPrimaryExpression extracts the primary expression from an expression that has no
// operators. Returns nil if the expression contains any binary or unary operators.
func GetPrimaryExpression(expr IExpressionContext) IPrimaryExpressionContext {
	postfix := getPostfixExpression(expr)
	if postfix == nil {
		return nil
	}
	return postfix.PrimaryExpression()
}

// getPostfixExpression descends an operator-free expr to its postfix expression.
func getPostfixExpression(expr IExpressionContext) IPostfixExpressionContext {
	if expr == nil {
		return nil
	}
	logicalOr := expr.LogicalOrExpression()
	if logicalOr == nil || len(logicalOr.AllLogicalAndExpression()) != 1 {
		return nil
	}
	ands := logicalOr.AllLogicalAndExpression()[0]
	if len(ands.AllEqualityExpression()) != 1 {
		return nil
	}
	eq := ands.AllEqualityExpression()[0]
	if len(eq.AllRelationalExpression()) != 1 {
		return nil
	}
	rel := eq.AllRelationalExpression()[0]
	if len(rel.AllAdditiveExpression()) != 1 {
		return nil
	}
	add := rel.AllAdditiveExpression()[0]
	if len(add.AllMultiplicativeExpression()) != 1 {
		return nil
	}
	mult := add.AllMultiplicativeExpression()[0]
	if len(mult.AllUnaryExpression()) != 1 {
		return nil
	}
	unary := mult.AllUnaryExpression()[0]
	pow := unary.PowerExpression()
	if pow == nil || pow.CARET() != nil {
		return nil
	}
	return pow.PostfixExpression()
}

// SoleOperand returns the primary expression node reduces to after removing
// parentheses, f32 and f64 casts, and unary minus, and whether the minus signs negate
// it. Returns nil if node contains any other operator.
func SoleOperand(node antlr.Tree) (IPrimaryExpressionContext, bool) {
	if primary, ok := node.(IPrimaryExpressionContext); ok {
		if primary.LPAREN() != nil && primary.Expression() != nil {
			return SoleOperand(primary.Expression())
		}
		if cast := primary.TypeCast(); cast != nil && isFloatType(cast.Type_()) {
			return SoleOperand(cast.Expression())
		}
		return primary, false
	}
	unary, isUnary := node.(IUnaryExpressionContext)
	if isUnary && unary.NOT() != nil {
		return nil, false
	}
	var sole antlr.Tree
	for _, child := range node.GetChildren() {
		if _, ok := child.(antlr.TerminalNode); ok {
			continue
		}
		if sole != nil {
			return nil, false
		}
		sole = child
	}
	if sole == nil {
		return nil, false
	}
	primary, negated := SoleOperand(sole)
	if primary != nil && isUnary && unary.MINUS() != nil {
		negated = !negated
	}
	return primary, negated
}

func isFloatType(t ITypeContext) bool {
	primitive := t.PrimitiveType()
	if primitive == nil || primitive.NumericType() == nil {
		return false
	}
	return primitive.NumericType().FloatType() != nil
}

// Declaration is a stage or a sequence declaration.
type Declaration interface {
	antlr.ParserRuleContext
	IDENTIFIER() antlr.TerminalNode
	LPAREN() antlr.TerminalNode
	RPAREN() antlr.TerminalNode
	InputList() IInputListContext
	Body() IBodyContext
}

// BodyVariable returns the variable that declares the stage or sequence decl, or nil.
func BodyVariable(decl antlr.ParserRuleContext) ILocalVariableContext {
	if decl == nil {
		return nil
	}
	value, ok := decl.GetParent().(IVariableBodyContext)
	if !ok {
		return nil
	}
	local, _ := value.GetParent().(ILocalVariableContext)
	return local
}

// VariableBody returns the stage or sequence that the variable declaration v declares.
func VariableBody(v IVariableDeclarationContext) Declaration {
	if v == nil || v.LocalVariable() == nil || v.LocalVariable().VariableBody() == nil {
		return nil
	}
	body := v.LocalVariable().VariableBody()
	if stage := body.StageDeclaration(); stage != nil {
		return stage
	}
	return body.SequenceDeclaration()
}

// DeclarationOf returns the stage or sequence that node declares, or nil.
func DeclarationOf(node interface {
	StageDeclaration() IStageDeclarationContext
	SequenceDeclaration() ISequenceDeclarationContext
},
) Declaration {
	if stage := node.StageDeclaration(); stage != nil {
		return stage
	}
	if sequence := node.SequenceDeclaration(); sequence != nil {
		return sequence
	}
	return nil
}

// BodyItems returns the items of body, and none for a body that did not parse.
func BodyItems(body IBodyContext) []IBodyItemContext {
	if body == nil {
		return nil
	}
	return body.AllBodyItem()
}

// InSequence reports whether the nearest stage or sequence that holds node is a
// sequence, so that node is a step or a part of one.
func InSequence(node antlr.Tree) bool {
	_, ok := holder(node).(ISequenceDeclarationContext)
	return ok
}

// InStage reports whether the nearest stage or sequence that holds node is a stage.
func InStage(node antlr.Tree) bool {
	_, ok := holder(node).(IStageDeclarationContext)
	return ok
}

// holder returns the nearest stage or sequence that holds node, or nil.
func holder(node antlr.Tree) Declaration {
	for n := node.GetParent(); n != nil; n = n.GetParent() {
		switch decl := n.(type) {
		case IStageDeclarationContext:
			return decl
		case ISequenceDeclarationContext:
			return decl
		}
	}
	return nil
}

// QualifiedNameParts returns the first segment of a qualified identifier and the rest,
// joined by dots: "math" and "avg" for `math.avg`, and "a" and "b.c" for `a.b.c`. It
// reads the terminal children, so a lexer keyword (AUTHORITY first, FOR last) works.
func QualifiedNameParts(qid IQualifiedIdentifierContext) (head, tail string) {
	head = terminalText(qid, 0)
	if qid.GetChildCount() == 3 {
		return head, terminalText(qid, 2)
	}
	return head, qid.GetText()[len(head)+1:]
}

func terminalText(qid IQualifiedIdentifierContext, i int) string {
	node, ok := qid.GetChild(i).(antlr.TerminalNode)
	if !ok {
		panic(fmt.Sprintf("qualified identifier child %d is a %T", i, qid.GetChild(i)))
	}
	return node.GetText()
}

// FunctionNameParts returns the head and tail of a function context's
// name. A bare function (set_authority()) returns (name, ""); a qualified
// one (math.avg()) returns (head, tail).
func FunctionNameParts(fn IFunctionContext) (head, tail string) {
	if qid := fn.QualifiedIdentifier(); qid != nil {
		return QualifiedNameParts(qid)
	}
	return fn.IDENTIFIER().GetText(), ""
}

// MemberPathName returns the dotted path that follows a call, or "" for no path.
func MemberPathName(path IMemberPathContext) string {
	if path == nil {
		return ""
	}
	ids := path.AllIDENTIFIER()
	segments := make([]string, len(ids))
	for i, id := range ids {
		segments[i] = id.GetText()
	}
	return strings.Join(segments, ".")
}

// FunctionName extracts the joined name from a function context. For
// resolution use FunctionNameParts.
func FunctionName(fn IFunctionContext) string {
	head, tail := FunctionNameParts(fn)
	if tail == "" {
		return head
	}
	return head + "." + tail
}

// Name is the name that a flow identifier, a primary expression, an assignment, or an
// authority entry holds.
type Name struct {
	// Head is the first segment, or the whole path of a quoted name, in NFC.
	Head string
	// Tail is every segment of a qualified name after the first, joined by dots, and
	// empty otherwise.
	Tail string
	// Quoted is true for a path in single quotes, which always names a channel.
	Quoted bool
	// Callee is true for a name that a call follows. It names a function or a module
	// member, never a channel.
	Callee bool
	// text is the source of a qualified name that holds no space, which Head and Tail
	// slice. String returns it without joining them.
	text string
	// stop is the last token of a dotted name or of a bare name in an expression.
	stop antlr.Token
}

// maxDashed is the most bytes after a name that Dashed reads: the length limit of a
// channel handle.
const maxDashed = 128

// Dashed returns n with the text after it that a channel handle with a dash would hold:
// "pt-01-raw" for the name pt in "pt-01-raw * 2", which Arc reads as a subtraction. It
// returns "" when no such text follows n in the source, or n has no source.
func (n Name) Dashed() string {
	if n.stop == nil {
		return ""
	}
	in, from := n.stop.GetInputStream(), n.stop.GetStop()+1
	if from >= in.Size() {
		return ""
	}
	after := in.GetText(from, min(from+maxDashed, in.Size())-1)
	end := strings.IndexFunc(after, func(r rune) bool {
		return r != '-' && r != '_' && (r < '0' || r > '9') &&
			(r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	})
	if end >= 0 {
		after = after[:end]
	}
	if after = strings.TrimRight(after, "-"); after == "" || after[0] != '-' {
		return ""
	}
	return n.String() + after
}

// KeywordSegment reports whether n is a dotted name with a keyword segment, which only
// a module member can be: a channel path with one needs quotes.
func (n Name) KeywordSegment() bool {
	return n.dotted() && (n.Head == LiteralAUTHORITY || n.Tail == LiteralFOR)
}

// ChannelText returns the text that names the channel at path in Arc: path as it is
// when Arc lexes each segment as one identifier and taken does not hold path, and path
// in single quotes otherwise. taken holds the text that a symbol other than a channel
// takes. The path must not be empty.
func ChannelText(path string, taken func(string) bool) string {
	for segment := range strings.SplitSeq(path, ".") {
		if !readable(segment) {
			return QuotePath(path)
		}
	}
	if taken(path) {
		return QuotePath(path)
	}
	return path
}

// QuoteHint returns the hint to write the channel at path in single quotes.
func QuoteHint(path string) string {
	return "to name a channel, write " + QuotePath(path)
}

// readable reports whether Arc lexes segment as one identifier.
func readable(segment string) bool {
	lexer := NewLexer(segment, Config{})
	lexer.RemoveErrorListeners()
	t := lexer.NextToken()
	return t.GetTokenType() == ArcLexerIDENTIFIER && t.GetText() == segment
}

var (
	pathEscaper   = strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`)
	pathUnescaper = strings.NewReplacer(`\\`, `\`, `\'`, `'`, `\n`, "\n", `\r`, "\r")
)

// QuotePath returns the text that names the channel at path in single quotes. The path
// must not be empty.
func QuotePath(path string) string {
	return "'" + pathEscaper.Replace(path) + "'"
}

// QuotedName returns the name that the text of a CHANNEL_PATH token holds.
func QuotedName(text string) Name {
	path := pathUnescaper.Replace(text[1 : len(text)-1])
	return Name{Head: norm.NFC.String(path), Quoted: true}
}

// Bare reports whether n is one identifier, which can name any symbol.
func (n Name) Bare() bool { return !n.Quoted && n.Tail == "" }

// dotted reports whether n is identifiers with dots between them, which name a channel
// or a member. It is false for a quoted name, even one whose path has folders.
func (n Name) dotted() bool { return !n.Quoted && n.Tail != "" }

// Text returns the Arc text that reads as n.
func (n Name) Text() string {
	if n.Quoted {
		return QuotePath(n.Head)
	}
	return n.String()
}

// String returns the joined name: head and tail with a dot between, or the path of a
// quoted name without its quotes. It returns "" for the zero Name.
func (n Name) String() string {
	if n.text != "" {
		return n.text
	}
	if n.Tail == "" {
		return n.Head
	}
	return n.Head + "." + n.Tail
}

func qualifiedName(qid IQualifiedIdentifierContext) Name {
	start, stop := qid.GetStart(), qid.GetStop()
	text := start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
	if strings.ContainsAny(text, " \t\r\n/") {
		head, tail := QualifiedNameParts(qid)
		return Name{Head: head, Tail: tail, stop: stop}
	}
	dot := strings.IndexByte(text, '.')
	return Name{Head: text[:dot], Tail: text[dot+1:], text: text, stop: stop}
}

// IdentifierName returns the name of a flow identifier. A bare identifier returns its
// name as the head; a qualified one (m.f) returns the head and the tail; a quoted one
// ('a.b') returns its path as the head.
func IdentifierName(id IIdentifierContext) Name {
	if qid := id.QualifiedIdentifier(); qid != nil {
		return qualifiedName(qid)
	}
	if path := id.CHANNEL_PATH(); path != nil {
		return QuotedName(path.GetText())
	}
	return Name{Head: id.IDENTIFIER().GetText()}
}

// PrimaryName returns the name of a primary expression. Bare (x) returns the name as
// the head; qualified (math.avg) returns the head and the tail; quoted ('a.b') returns
// the path as the head. It returns the zero Name when the primary is not a name.
func PrimaryName(primary IPrimaryExpressionContext) Name {
	if qid := primary.QualifiedIdentifier(); qid != nil {
		n := qualifiedName(qid)
		n.Callee = isCallee(primary)
		return n
	}
	if id := primary.IDENTIFIER(); id != nil {
		return Name{Head: id.GetText(), Callee: isCallee(primary), stop: id.GetSymbol()}
	}
	if path := primary.CHANNEL_PATH(); path != nil {
		n := QuotedName(path.GetText())
		n.Callee = isCallee(primary)
		return n
	}
	return Name{}
}

// isCallee reports whether a call follows primary.
func isCallee(primary IPrimaryExpressionContext) bool {
	postfix, ok := primary.GetParent().(IPostfixExpressionContext)
	if !ok || postfix.GetChildCount() < 2 {
		return false
	}
	_, ok = postfix.GetChild(1).(IFunctionCallSuffixContext)
	return ok
}

// AssignmentName returns the name of an assignment's target.
func AssignmentName(a IAssignmentContext) Name {
	if qid := a.QualifiedIdentifier(); qid != nil {
		return qualifiedName(qid)
	}
	if path := a.CHANNEL_PATH(); path != nil {
		return QuotedName(path.GetText())
	}
	return Name{Head: a.IDENTIFIER().GetText()}
}

// AuthorityEntryName returns the channel that an authority entry names, and the zero
// Name for the default entry.
func AuthorityEntryName(e IAuthorityEntryContext) Name {
	if qid := e.QualifiedIdentifier(); qid != nil {
		return qualifiedName(qid)
	}
	if path := e.CHANNEL_PATH(); path != nil {
		return QuotedName(path.GetText())
	}
	if id := e.IDENTIFIER(); id != nil {
		return Name{Head: id.GetText()}
	}
	return Name{}
}

// ImportEntry is one collected import. Path is the dotted source path
// ("math", "math.trig"); Alias is the user-visible qualifier.
type ImportEntry struct {
	Path  string
	Alias string
	AST   IImportItemContext
}

// importPathText returns the dotted source text of an importPath.
// AUTHORITY is a lexer keyword, so the head is read separately.
func importPathText(p IImportPathContext) string {
	var b strings.Builder
	if head := p.ImportPathHead(); head != nil {
		if id := head.IDENTIFIER(); id != nil {
			b.WriteString(id.GetText())
		} else if auth := head.AUTHORITY(); auth != nil {
			b.WriteString(auth.GetText())
		}
	}
	for _, id := range p.AllIDENTIFIER() {
		b.WriteByte('.')
		b.WriteString(id.GetText())
	}
	return b.String()
}

// importAlias returns the user-visible alias: the AS clause identifier
// when present, otherwise the last path segment.
func importAlias(item IImportItemContext) string {
	if item.AS() != nil {
		if id := item.IDENTIFIER(); id != nil {
			return id.GetText()
		}
	}
	path := importPathText(item.ImportPath())
	if _, name, ok := strings.CutLast(path, "."); ok {
		return name
	}
	return path
}

// Imports collects every importStatement entry from a program in source order.
func Imports(prog IProgramContext) []ImportEntry {
	if prog == nil {
		return nil
	}
	var entries []ImportEntry
	for _, item := range prog.AllTopLevelItem() {
		stmt := item.ImportStatement()
		if stmt == nil {
			continue
		}
		for _, imp := range stmt.AllImportItem() {
			entries = append(entries, ImportEntry{
				Path:  importPathText(imp.ImportPath()),
				Alias: importAlias(imp),
				AST:   imp,
			})
		}
	}
	return entries
}

// GetExpressionText extracts the source text of an expression from the token stream.
func GetExpressionText(expr IExpressionContext) string {
	if expr == nil {
		return ""
	}
	start := expr.GetStart()
	stop := expr.GetStop()
	if start != nil && stop != nil {
		stream := start.GetTokenSource().GetInputStream()
		if stream != nil {
			return stream.GetText(start.GetStart(), stop.GetStop())
		}
	}
	return expr.GetText()
}
