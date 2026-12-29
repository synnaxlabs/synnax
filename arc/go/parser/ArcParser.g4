// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

parser grammar ArcParser;

options {
    tokenVocab = ArcLexer;
}

// The lexer never makes these tokens. The parser marks a '(' that touches its operand,
// and the fast parse shows a '[' after a postfix expression to prediction as the other.
tokens {
    CALL_LPAREN,
    INDEX_LBRACKET,
    STRUCT_LBRACE
}

// =============================================================================
// Entry Point
// =============================================================================

program
    : topLevelItem* EOF
    ;

topLevelItem
    : importStatement
    | authorityBlock
    | EXPORT? functionDeclaration
    | structDeclaration
    | flowStatement
    | EXPORT? sequenceDeclaration
    | EXPORT? stageDeclaration
    | EXPORT? variableDeclaration
    | assignment
    ;

// =============================================================================
// Imports
// =============================================================================

importStatement
    : IMPORT importItem
    | IMPORT LPAREN importItem* RPAREN
    ;

importItem
    : importPath (AS IDENTIFIER)?
    ;

// AUTHORITY is a lexer keyword that also names a module, so it is allowed as
// the head of a path. Subsequent segments are IDENTIFIER.
importPath
    : importPathHead (DOT IDENTIFIER)*
    ;

importPathHead
    : IDENTIFIER
    | AUTHORITY
    ;

// =============================================================================
// Authority Declarations
// =============================================================================

authorityBlock
    : AUTHORITY INTEGER_LITERAL
    | AUTHORITY LPAREN authorityEntry* RPAREN
    ;

authorityEntry
    : INTEGER_LITERAL
    | IDENTIFIER INTEGER_LITERAL
    | qualifiedIdentifier INTEGER_LITERAL
    | CHANNEL_PATH INTEGER_LITERAL
    ;

// =============================================================================
// Function Declarations
// =============================================================================

// func scale(param f64) {trigger f64} f64 { ... }
// func helper(param f64) f64 { ... }
functionDeclaration
    : FUNC IDENTIFIER LPAREN inputList? RPAREN (LBRACE triggerList? RBRACE)?
      outputType? block
    ;

triggerList
    : trigger (COMMA trigger)* COMMA?
    ;

trigger
    : IDENTIFIER type (ASSIGN literal)?
    ;

outputType
    : type                                          // Unnamed single output: f64
    | structType                                    // A struct, which the analyzer rejects
    | IDENTIFIER type                               // Named single output without parens: result f64
    | multiOutputBlock                              // Multiple or single named outputs with parens
    ;

multiOutputBlock
    : (LPAREN | CALL_LPAREN) namedOutput (COMMA namedOutput)* COMMA? RPAREN
    ;

namedOutput
    : IDENTIFIER type
    ;

inputList
    : input (COMMA input)* COMMA?
    ;

input
    : IDENTIFIER (type | bodyType | structType) (ASSIGN literal)?
    ;

// The type of a parameter that takes a struct, such as tank or lib.tank.
structType
    : identifier
    ;

// The type of a parameter that takes a stage or a sequence, such as sequence abort.
bodyType
    : (STAGE | SEQUENCE) (identifier | memberList)?
    ;

// The members that a parameter needs. A comma between two members is optional.
memberList
    : LBRACE memberType (COMMA? memberType)* COMMA? RBRACE
    ;

memberType
    : STAGE IDENTIFIER
    | SEQUENCE IDENTIFIER memberList?
    ;

// =============================================================================
// Struct Declarations
// =============================================================================

// A struct does not have these yet. Each one can come later with no break.
//   1. A default for a field. A value must give each field.
//   2. A struct as a field.
//   3. A channel folder as the value of a struct.
//   4. A struct variable below the top level, where a variable can change.

// struct tank { pt chan f32, limit f32 }
structDeclaration
    : EXPORT? STRUCT name=IDENTIFIER
      LBRACE (structField (COMMA structField)* COMMA?)? RBRACE
    ;

// The analyzer rejects a field that is a struct.
structField
    : IDENTIFIER (type | structType)
    ;

// tank{pt = a_pt, limit = 300}
structValue
    : identifier STRUCT_LBRACE
      (structFieldValue (COMMA structFieldValue)* COMMA?)? RBRACE
    ;

structFieldValue
    : IDENTIFIER ASSIGN expression
    ;

// =============================================================================
// Sequence and Stage Declarations
// =============================================================================

// sequence main { stage precheck { } stage pressurization { } }
// sequence { 1 -> valve_cmd   wait(duration=2s)   0 -> valve_cmd }
// sequence { 1 -> valve_cmd, wait(duration=2s), 0 -> valve_cmd }
sequenceDeclaration
    : SEQUENCE IDENTIFIER? (LPAREN inputList? RPAREN)? body
    ;

// stage precheck { items... }
// stage { items... }
stageDeclaration
    : STAGE IDENTIFIER? (LPAREN inputList? RPAREN)? body
    ;

// The items of a stage or a sequence. A comma between two items is optional.
body
    : LBRACE (bodyItem (COMMA? bodyItem)* COMMA?)? RBRACE
    ;

bodyItem
    : stageDeclaration
    | sequenceDeclaration
    | variableDeclaration
    | assignment
    | flowStatement
    | singleInvocation
    ;

singleInvocation
    : function
    | expression
    ;

// =============================================================================
// Inter-Stage Flow
// =============================================================================

flowStatement
    : (routingTable | flowNode) (flowOperator (routingTable | flowNode))+
    ;

flowOperator
    : ARROW        // -> (continuous flow)
    | TRANSITION   // => (conditional flow)
    ;

routingTable
    : LBRACE routingEntry (COMMA routingEntry)* COMMA? RBRACE
    ;

// SY-5483: a routingTable at the head of a flowStatement (an input table) and the
// trailing `COLON IDENTIFIER` on an entry parse but are unsupported and undocumented.
routingEntry
    : routingKey COLON flowNode (flowOperator flowNode)* (COLON IDENTIFIER)?
    ;

// TRUE and FALSE are lexer keywords but also valid routing-table keys
// (select's outputs). Without these the IDENTIFIER-only rule rejects them (SY-4619).
routingKey
    : IDENTIFIER
    | TRUE
    | FALSE
    ;

// A name whose '(' touches it is an instantiation, never a bare identifier, so
// `sensor -> filter(50.0)` is one node while `filter` and `(50.0)` on separate lines
// stay two items. The guard is a left-edge predicate so prediction sees it.
flowNode
    : {!p.CalleeTouchesParen()}? identifier // Channel, stage, or sequence name
    | function memberPath?  // A call, or a new copy that starts at a member
    | expression
    | stageDeclaration      // Anonymous stage body as a routing target
    | sequenceDeclaration   // Anonymous sequence body as a routing target
    | NEXT              // Continue to next stage
    ;

identifier
    : IDENTIFIER
    | qualifiedIdentifier
    | CHANNEL_PATH
    ;

function
    : {p.CalleeTouchesParen()}? qualifiedIdentifier inputValues
    | {p.CalleeTouchesParen()}? IDENTIFIER inputValues
    ;

// The .three of tour().three
memberPath
    : (DOT IDENTIFIER)+
    ;

// AUTHORITY is a lexer keyword but also a valid module name
// (authority.set). FOR is a lexer keyword but also a valid module
// member name (stable.for). Without these alternatives the lexer
// tokenizes them as keywords and the IDENTIFIER-only rule rejects them.
qualifiedIdentifier
    : IDENTIFIER (DOT IDENTIFIER)+
    | IDENTIFIER DOT FOR
    | AUTHORITY DOT IDENTIFIER
    ;

inputValues
    : CALL_LPAREN RPAREN                      // Empty inputs
    | CALL_LPAREN namedInputValues RPAREN     // All named
    | CALL_LPAREN anonymousInputValues RPAREN // All anonymous
    ;

namedInputValues
    : namedInputValue (COMMA namedInputValue)* COMMA?
    ;

namedInputValue
    : IDENTIFIER ASSIGN expression
    ;

anonymousInputValues
    : expression (COMMA expression)* COMMA?
    ;

argumentList
    : expression (COMMA expression)* COMMA?
    ;

// =============================================================================
// Blocks and Statements
// =============================================================================

block
    : LBRACE statement* RBRACE
    ;

statement
    : variableDeclaration
    | assignment
    | ifStatement
    | forStatement
    | breakStatement
    | continueStatement
    | returnStatement
    | expression
    ;

variableDeclaration
    : localVariable
    | statefulVariable
    ;

localVariable
    : IDENTIFIER DECLARE (expression | variableBody)
    | IDENTIFIER type DECLARE expression
    ;

// The sequence { items... } of main := sequence { items... }
variableBody
    : sequenceDeclaration
    | stageDeclaration
    ;

statefulVariable
    : IDENTIFIER STATE_DECLARE expression
    | IDENTIFIER type STATE_DECLARE expression
    ;

assignment
    : IDENTIFIER ASSIGN expression
    | IDENTIFIER indexOrSlice ASSIGN expression
    | IDENTIFIER compoundOp expression
    | IDENTIFIER indexOrSlice compoundOp expression
    | qualifiedIdentifier ASSIGN expression
    | qualifiedIdentifier compoundOp expression
    | CHANNEL_PATH ASSIGN expression
    | CHANNEL_PATH indexOrSlice ASSIGN expression
    | CHANNEL_PATH compoundOp expression
    | CHANNEL_PATH indexOrSlice compoundOp expression
    ;

compoundOp
    : PLUS_ASSIGN
    | MINUS_ASSIGN
    | STAR_ASSIGN
    | SLASH_ASSIGN
    | PERCENT_ASSIGN
    ;

ifStatement
    : IF expression block elseIfClause* elseClause?
    ;

elseIfClause
    : ELSE IF expression block
    ;

elseClause
    : ELSE block
    ;

forStatement
    : FOR forClause block
    ;

forClause
    : IDENTIFIER COMMA IDENTIFIER DECLARE expression
    | IDENTIFIER DECLARE expression
    | expression
    |
    ;

breakStatement
    : BREAK
    ;

continueStatement
    : CONTINUE
    ;

returnStatement
    : RETURN expression?
    ;

// =============================================================================
// Types
// =============================================================================

type
    : primitiveType unitSuffix?
    | channelType
    | seriesType
    ;

unitSuffix
    : IDENTIFIER
    ;

primitiveType
    : numericType
    | STR
    | BOOL
    ;

numericType
    : integerType
    | floatType
    ;

integerType
    : I8 | I16 | I32 | I64
    | U8 | U16 | U32 | U64
    ;

floatType
    : F32 | F64
    ;

channelType
    : CHAN primitiveType unitSuffix?
    | CHAN seriesType
    ;

seriesType
    : SERIES primitiveType unitSuffix?
    ;

// =============================================================================
// Expressions
// =============================================================================

expression
    : logicalOrExpression
    ;

logicalOrExpression
    : logicalAndExpression (OR logicalAndExpression)*
    ;

logicalAndExpression
    : equalityExpression (AND equalityExpression)*
    ;

equalityExpression
    : relationalExpression ((EQ | NEQ) relationalExpression)*
    ;

relationalExpression
    : additiveExpression ((LT | GT | LEQ | GEQ) additiveExpression)*
    ;

additiveExpression
    : multiplicativeExpression ((PLUS | MINUS) multiplicativeExpression)*
    ;

multiplicativeExpression
    : unaryExpression ((STAR | SLASH | PERCENT) unaryExpression)*
    ;

unaryExpression
    : MINUS unaryExpression
    | NOT unaryExpression
    | powerExpression
    ;

// ^ binds tighter than unary minus and is right-associative: -2 ^ 2 is -(2 ^ 2).
powerExpression
    : postfixExpression (CARET unaryExpression)?
    ;

postfixExpression
    : primaryExpression (indexOrSlice | functionCallSuffix)*
    ;

indexOrSlice
    : (LBRACKET | INDEX_LBRACKET) expression RBRACKET                       // Index
    | (LBRACKET | INDEX_LBRACKET) expression? COLON expression? RBRACKET    // Slice
    ;

functionCallSuffix
    : CALL_LPAREN (namedInputValues | argumentList)? RPAREN
    ;

primaryExpression
    : literal
    | structValue
    | qualifiedIdentifier
    | IDENTIFIER
    | CHANNEL_PATH
    | LPAREN expression RPAREN
    | typeCast
    ;

typeCast
    : type (LPAREN | CALL_LPAREN) expression RPAREN
    ;

// =============================================================================
// Literals
// =============================================================================

literal
    : numericLiteral
    | STR_LITERAL
    | STR_LITERAL_MULTI
    | seriesLiteral
    | booleanLiteral
    ;

// Numeric literal with optional unit suffix.
// The unit suffix (IDENTIFIER) is only consumed if it immediately follows
// the number with no whitespace. This is checked via semantic predicate.
numericLiteral
    : MINUS? (INTEGER_LITERAL | FLOAT_LITERAL)
      ({p.TokensAdjacent(p.GetTokenStream().LT(-1), p.GetTokenStream().LT(1))}? IDENTIFIER)?
    ;

seriesLiteral
    : LBRACKET expressionList? RBRACKET
    ;

booleanLiteral
    : TRUE | FALSE
    ;

expressionList
    : expression (COMMA expression)* COMMA?
    ;
