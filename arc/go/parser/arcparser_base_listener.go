// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Code generated from ArcParser.g4 by ANTLR 4.13.2. DO NOT EDIT.

package parser // ArcParser
import "github.com/antlr4-go/antlr/v4"

// BaseArcParserListener is a complete listener for a parse tree produced by ArcParser.
type BaseArcParserListener struct{}

var _ ArcParserListener = &BaseArcParserListener{}

// VisitTerminal is called when a terminal node is visited.
func (s *BaseArcParserListener) VisitTerminal(node antlr.TerminalNode) {}

// VisitErrorNode is called when an error node is visited.
func (s *BaseArcParserListener) VisitErrorNode(node antlr.ErrorNode) {}

// EnterEveryRule is called when any rule is entered.
func (s *BaseArcParserListener) EnterEveryRule(ctx antlr.ParserRuleContext) {}

// ExitEveryRule is called when any rule is exited.
func (s *BaseArcParserListener) ExitEveryRule(ctx antlr.ParserRuleContext) {}

// EnterProgram is called when production program is entered.
func (s *BaseArcParserListener) EnterProgram(ctx *ProgramContext) {}

// ExitProgram is called when production program is exited.
func (s *BaseArcParserListener) ExitProgram(ctx *ProgramContext) {}

// EnterTopLevelItem is called when production topLevelItem is entered.
func (s *BaseArcParserListener) EnterTopLevelItem(ctx *TopLevelItemContext) {}

// ExitTopLevelItem is called when production topLevelItem is exited.
func (s *BaseArcParserListener) ExitTopLevelItem(ctx *TopLevelItemContext) {}

// EnterImportStatement is called when production importStatement is entered.
func (s *BaseArcParserListener) EnterImportStatement(ctx *ImportStatementContext) {}

// ExitImportStatement is called when production importStatement is exited.
func (s *BaseArcParserListener) ExitImportStatement(ctx *ImportStatementContext) {}

// EnterImportItem is called when production importItem is entered.
func (s *BaseArcParserListener) EnterImportItem(ctx *ImportItemContext) {}

// ExitImportItem is called when production importItem is exited.
func (s *BaseArcParserListener) ExitImportItem(ctx *ImportItemContext) {}

// EnterImportPath is called when production importPath is entered.
func (s *BaseArcParserListener) EnterImportPath(ctx *ImportPathContext) {}

// ExitImportPath is called when production importPath is exited.
func (s *BaseArcParserListener) ExitImportPath(ctx *ImportPathContext) {}

// EnterImportPathHead is called when production importPathHead is entered.
func (s *BaseArcParserListener) EnterImportPathHead(ctx *ImportPathHeadContext) {}

// ExitImportPathHead is called when production importPathHead is exited.
func (s *BaseArcParserListener) ExitImportPathHead(ctx *ImportPathHeadContext) {}

// EnterAuthorityBlock is called when production authorityBlock is entered.
func (s *BaseArcParserListener) EnterAuthorityBlock(ctx *AuthorityBlockContext) {}

// ExitAuthorityBlock is called when production authorityBlock is exited.
func (s *BaseArcParserListener) ExitAuthorityBlock(ctx *AuthorityBlockContext) {}

// EnterAuthorityEntry is called when production authorityEntry is entered.
func (s *BaseArcParserListener) EnterAuthorityEntry(ctx *AuthorityEntryContext) {}

// ExitAuthorityEntry is called when production authorityEntry is exited.
func (s *BaseArcParserListener) ExitAuthorityEntry(ctx *AuthorityEntryContext) {}

// EnterFunctionDeclaration is called when production functionDeclaration is entered.
func (s *BaseArcParserListener) EnterFunctionDeclaration(ctx *FunctionDeclarationContext) {}

// ExitFunctionDeclaration is called when production functionDeclaration is exited.
func (s *BaseArcParserListener) ExitFunctionDeclaration(ctx *FunctionDeclarationContext) {}

// EnterTriggerList is called when production triggerList is entered.
func (s *BaseArcParserListener) EnterTriggerList(ctx *TriggerListContext) {}

// ExitTriggerList is called when production triggerList is exited.
func (s *BaseArcParserListener) ExitTriggerList(ctx *TriggerListContext) {}

// EnterTrigger is called when production trigger is entered.
func (s *BaseArcParserListener) EnterTrigger(ctx *TriggerContext) {}

// ExitTrigger is called when production trigger is exited.
func (s *BaseArcParserListener) ExitTrigger(ctx *TriggerContext) {}

// EnterOutputType is called when production outputType is entered.
func (s *BaseArcParserListener) EnterOutputType(ctx *OutputTypeContext) {}

// ExitOutputType is called when production outputType is exited.
func (s *BaseArcParserListener) ExitOutputType(ctx *OutputTypeContext) {}

// EnterMultiOutputBlock is called when production multiOutputBlock is entered.
func (s *BaseArcParserListener) EnterMultiOutputBlock(ctx *MultiOutputBlockContext) {}

// ExitMultiOutputBlock is called when production multiOutputBlock is exited.
func (s *BaseArcParserListener) ExitMultiOutputBlock(ctx *MultiOutputBlockContext) {}

// EnterNamedOutput is called when production namedOutput is entered.
func (s *BaseArcParserListener) EnterNamedOutput(ctx *NamedOutputContext) {}

// ExitNamedOutput is called when production namedOutput is exited.
func (s *BaseArcParserListener) ExitNamedOutput(ctx *NamedOutputContext) {}

// EnterInputList is called when production inputList is entered.
func (s *BaseArcParserListener) EnterInputList(ctx *InputListContext) {}

// ExitInputList is called when production inputList is exited.
func (s *BaseArcParserListener) ExitInputList(ctx *InputListContext) {}

// EnterInput is called when production input is entered.
func (s *BaseArcParserListener) EnterInput(ctx *InputContext) {}

// ExitInput is called when production input is exited.
func (s *BaseArcParserListener) ExitInput(ctx *InputContext) {}

// EnterStructType is called when production structType is entered.
func (s *BaseArcParserListener) EnterStructType(ctx *StructTypeContext) {}

// ExitStructType is called when production structType is exited.
func (s *BaseArcParserListener) ExitStructType(ctx *StructTypeContext) {}

// EnterBodyType is called when production bodyType is entered.
func (s *BaseArcParserListener) EnterBodyType(ctx *BodyTypeContext) {}

// ExitBodyType is called when production bodyType is exited.
func (s *BaseArcParserListener) ExitBodyType(ctx *BodyTypeContext) {}

// EnterMemberList is called when production memberList is entered.
func (s *BaseArcParserListener) EnterMemberList(ctx *MemberListContext) {}

// ExitMemberList is called when production memberList is exited.
func (s *BaseArcParserListener) ExitMemberList(ctx *MemberListContext) {}

// EnterMemberType is called when production memberType is entered.
func (s *BaseArcParserListener) EnterMemberType(ctx *MemberTypeContext) {}

// ExitMemberType is called when production memberType is exited.
func (s *BaseArcParserListener) ExitMemberType(ctx *MemberTypeContext) {}

// EnterStructDeclaration is called when production structDeclaration is entered.
func (s *BaseArcParserListener) EnterStructDeclaration(ctx *StructDeclarationContext) {}

// ExitStructDeclaration is called when production structDeclaration is exited.
func (s *BaseArcParserListener) ExitStructDeclaration(ctx *StructDeclarationContext) {}

// EnterStructField is called when production structField is entered.
func (s *BaseArcParserListener) EnterStructField(ctx *StructFieldContext) {}

// ExitStructField is called when production structField is exited.
func (s *BaseArcParserListener) ExitStructField(ctx *StructFieldContext) {}

// EnterStructValue is called when production structValue is entered.
func (s *BaseArcParserListener) EnterStructValue(ctx *StructValueContext) {}

// ExitStructValue is called when production structValue is exited.
func (s *BaseArcParserListener) ExitStructValue(ctx *StructValueContext) {}

// EnterStructFieldValue is called when production structFieldValue is entered.
func (s *BaseArcParserListener) EnterStructFieldValue(ctx *StructFieldValueContext) {}

// ExitStructFieldValue is called when production structFieldValue is exited.
func (s *BaseArcParserListener) ExitStructFieldValue(ctx *StructFieldValueContext) {}

// EnterSequenceDeclaration is called when production sequenceDeclaration is entered.
func (s *BaseArcParserListener) EnterSequenceDeclaration(ctx *SequenceDeclarationContext) {}

// ExitSequenceDeclaration is called when production sequenceDeclaration is exited.
func (s *BaseArcParserListener) ExitSequenceDeclaration(ctx *SequenceDeclarationContext) {}

// EnterStageDeclaration is called when production stageDeclaration is entered.
func (s *BaseArcParserListener) EnterStageDeclaration(ctx *StageDeclarationContext) {}

// ExitStageDeclaration is called when production stageDeclaration is exited.
func (s *BaseArcParserListener) ExitStageDeclaration(ctx *StageDeclarationContext) {}

// EnterBody is called when production body is entered.
func (s *BaseArcParserListener) EnterBody(ctx *BodyContext) {}

// ExitBody is called when production body is exited.
func (s *BaseArcParserListener) ExitBody(ctx *BodyContext) {}

// EnterBodyItem is called when production bodyItem is entered.
func (s *BaseArcParserListener) EnterBodyItem(ctx *BodyItemContext) {}

// ExitBodyItem is called when production bodyItem is exited.
func (s *BaseArcParserListener) ExitBodyItem(ctx *BodyItemContext) {}

// EnterSingleInvocation is called when production singleInvocation is entered.
func (s *BaseArcParserListener) EnterSingleInvocation(ctx *SingleInvocationContext) {}

// ExitSingleInvocation is called when production singleInvocation is exited.
func (s *BaseArcParserListener) ExitSingleInvocation(ctx *SingleInvocationContext) {}

// EnterFlowStatement is called when production flowStatement is entered.
func (s *BaseArcParserListener) EnterFlowStatement(ctx *FlowStatementContext) {}

// ExitFlowStatement is called when production flowStatement is exited.
func (s *BaseArcParserListener) ExitFlowStatement(ctx *FlowStatementContext) {}

// EnterFlowOperator is called when production flowOperator is entered.
func (s *BaseArcParserListener) EnterFlowOperator(ctx *FlowOperatorContext) {}

// ExitFlowOperator is called when production flowOperator is exited.
func (s *BaseArcParserListener) ExitFlowOperator(ctx *FlowOperatorContext) {}

// EnterRoutingTable is called when production routingTable is entered.
func (s *BaseArcParserListener) EnterRoutingTable(ctx *RoutingTableContext) {}

// ExitRoutingTable is called when production routingTable is exited.
func (s *BaseArcParserListener) ExitRoutingTable(ctx *RoutingTableContext) {}

// EnterRoutingEntry is called when production routingEntry is entered.
func (s *BaseArcParserListener) EnterRoutingEntry(ctx *RoutingEntryContext) {}

// ExitRoutingEntry is called when production routingEntry is exited.
func (s *BaseArcParserListener) ExitRoutingEntry(ctx *RoutingEntryContext) {}

// EnterRoutingKey is called when production routingKey is entered.
func (s *BaseArcParserListener) EnterRoutingKey(ctx *RoutingKeyContext) {}

// ExitRoutingKey is called when production routingKey is exited.
func (s *BaseArcParserListener) ExitRoutingKey(ctx *RoutingKeyContext) {}

// EnterFlowNode is called when production flowNode is entered.
func (s *BaseArcParserListener) EnterFlowNode(ctx *FlowNodeContext) {}

// ExitFlowNode is called when production flowNode is exited.
func (s *BaseArcParserListener) ExitFlowNode(ctx *FlowNodeContext) {}

// EnterIdentifier is called when production identifier is entered.
func (s *BaseArcParserListener) EnterIdentifier(ctx *IdentifierContext) {}

// ExitIdentifier is called when production identifier is exited.
func (s *BaseArcParserListener) ExitIdentifier(ctx *IdentifierContext) {}

// EnterFunction is called when production function is entered.
func (s *BaseArcParserListener) EnterFunction(ctx *FunctionContext) {}

// ExitFunction is called when production function is exited.
func (s *BaseArcParserListener) ExitFunction(ctx *FunctionContext) {}

// EnterMemberPath is called when production memberPath is entered.
func (s *BaseArcParserListener) EnterMemberPath(ctx *MemberPathContext) {}

// ExitMemberPath is called when production memberPath is exited.
func (s *BaseArcParserListener) ExitMemberPath(ctx *MemberPathContext) {}

// EnterQualifiedIdentifier is called when production qualifiedIdentifier is entered.
func (s *BaseArcParserListener) EnterQualifiedIdentifier(ctx *QualifiedIdentifierContext) {}

// ExitQualifiedIdentifier is called when production qualifiedIdentifier is exited.
func (s *BaseArcParserListener) ExitQualifiedIdentifier(ctx *QualifiedIdentifierContext) {}

// EnterInputValues is called when production inputValues is entered.
func (s *BaseArcParserListener) EnterInputValues(ctx *InputValuesContext) {}

// ExitInputValues is called when production inputValues is exited.
func (s *BaseArcParserListener) ExitInputValues(ctx *InputValuesContext) {}

// EnterNamedInputValues is called when production namedInputValues is entered.
func (s *BaseArcParserListener) EnterNamedInputValues(ctx *NamedInputValuesContext) {}

// ExitNamedInputValues is called when production namedInputValues is exited.
func (s *BaseArcParserListener) ExitNamedInputValues(ctx *NamedInputValuesContext) {}

// EnterNamedInputValue is called when production namedInputValue is entered.
func (s *BaseArcParserListener) EnterNamedInputValue(ctx *NamedInputValueContext) {}

// ExitNamedInputValue is called when production namedInputValue is exited.
func (s *BaseArcParserListener) ExitNamedInputValue(ctx *NamedInputValueContext) {}

// EnterAnonymousInputValues is called when production anonymousInputValues is entered.
func (s *BaseArcParserListener) EnterAnonymousInputValues(ctx *AnonymousInputValuesContext) {}

// ExitAnonymousInputValues is called when production anonymousInputValues is exited.
func (s *BaseArcParserListener) ExitAnonymousInputValues(ctx *AnonymousInputValuesContext) {}

// EnterArgumentList is called when production argumentList is entered.
func (s *BaseArcParserListener) EnterArgumentList(ctx *ArgumentListContext) {}

// ExitArgumentList is called when production argumentList is exited.
func (s *BaseArcParserListener) ExitArgumentList(ctx *ArgumentListContext) {}

// EnterBlock is called when production block is entered.
func (s *BaseArcParserListener) EnterBlock(ctx *BlockContext) {}

// ExitBlock is called when production block is exited.
func (s *BaseArcParserListener) ExitBlock(ctx *BlockContext) {}

// EnterStatement is called when production statement is entered.
func (s *BaseArcParserListener) EnterStatement(ctx *StatementContext) {}

// ExitStatement is called when production statement is exited.
func (s *BaseArcParserListener) ExitStatement(ctx *StatementContext) {}

// EnterVariableDeclaration is called when production variableDeclaration is entered.
func (s *BaseArcParserListener) EnterVariableDeclaration(ctx *VariableDeclarationContext) {}

// ExitVariableDeclaration is called when production variableDeclaration is exited.
func (s *BaseArcParserListener) ExitVariableDeclaration(ctx *VariableDeclarationContext) {}

// EnterLocalVariable is called when production localVariable is entered.
func (s *BaseArcParserListener) EnterLocalVariable(ctx *LocalVariableContext) {}

// ExitLocalVariable is called when production localVariable is exited.
func (s *BaseArcParserListener) ExitLocalVariable(ctx *LocalVariableContext) {}

// EnterVariableBody is called when production variableBody is entered.
func (s *BaseArcParserListener) EnterVariableBody(ctx *VariableBodyContext) {}

// ExitVariableBody is called when production variableBody is exited.
func (s *BaseArcParserListener) ExitVariableBody(ctx *VariableBodyContext) {}

// EnterStatefulVariable is called when production statefulVariable is entered.
func (s *BaseArcParserListener) EnterStatefulVariable(ctx *StatefulVariableContext) {}

// ExitStatefulVariable is called when production statefulVariable is exited.
func (s *BaseArcParserListener) ExitStatefulVariable(ctx *StatefulVariableContext) {}

// EnterAssignment is called when production assignment is entered.
func (s *BaseArcParserListener) EnterAssignment(ctx *AssignmentContext) {}

// ExitAssignment is called when production assignment is exited.
func (s *BaseArcParserListener) ExitAssignment(ctx *AssignmentContext) {}

// EnterCompoundOp is called when production compoundOp is entered.
func (s *BaseArcParserListener) EnterCompoundOp(ctx *CompoundOpContext) {}

// ExitCompoundOp is called when production compoundOp is exited.
func (s *BaseArcParserListener) ExitCompoundOp(ctx *CompoundOpContext) {}

// EnterIfStatement is called when production ifStatement is entered.
func (s *BaseArcParserListener) EnterIfStatement(ctx *IfStatementContext) {}

// ExitIfStatement is called when production ifStatement is exited.
func (s *BaseArcParserListener) ExitIfStatement(ctx *IfStatementContext) {}

// EnterElseIfClause is called when production elseIfClause is entered.
func (s *BaseArcParserListener) EnterElseIfClause(ctx *ElseIfClauseContext) {}

// ExitElseIfClause is called when production elseIfClause is exited.
func (s *BaseArcParserListener) ExitElseIfClause(ctx *ElseIfClauseContext) {}

// EnterElseClause is called when production elseClause is entered.
func (s *BaseArcParserListener) EnterElseClause(ctx *ElseClauseContext) {}

// ExitElseClause is called when production elseClause is exited.
func (s *BaseArcParserListener) ExitElseClause(ctx *ElseClauseContext) {}

// EnterForStatement is called when production forStatement is entered.
func (s *BaseArcParserListener) EnterForStatement(ctx *ForStatementContext) {}

// ExitForStatement is called when production forStatement is exited.
func (s *BaseArcParserListener) ExitForStatement(ctx *ForStatementContext) {}

// EnterForClause is called when production forClause is entered.
func (s *BaseArcParserListener) EnterForClause(ctx *ForClauseContext) {}

// ExitForClause is called when production forClause is exited.
func (s *BaseArcParserListener) ExitForClause(ctx *ForClauseContext) {}

// EnterBreakStatement is called when production breakStatement is entered.
func (s *BaseArcParserListener) EnterBreakStatement(ctx *BreakStatementContext) {}

// ExitBreakStatement is called when production breakStatement is exited.
func (s *BaseArcParserListener) ExitBreakStatement(ctx *BreakStatementContext) {}

// EnterContinueStatement is called when production continueStatement is entered.
func (s *BaseArcParserListener) EnterContinueStatement(ctx *ContinueStatementContext) {}

// ExitContinueStatement is called when production continueStatement is exited.
func (s *BaseArcParserListener) ExitContinueStatement(ctx *ContinueStatementContext) {}

// EnterReturnStatement is called when production returnStatement is entered.
func (s *BaseArcParserListener) EnterReturnStatement(ctx *ReturnStatementContext) {}

// ExitReturnStatement is called when production returnStatement is exited.
func (s *BaseArcParserListener) ExitReturnStatement(ctx *ReturnStatementContext) {}

// EnterType is called when production type is entered.
func (s *BaseArcParserListener) EnterType(ctx *TypeContext) {}

// ExitType is called when production type is exited.
func (s *BaseArcParserListener) ExitType(ctx *TypeContext) {}

// EnterUnitSuffix is called when production unitSuffix is entered.
func (s *BaseArcParserListener) EnterUnitSuffix(ctx *UnitSuffixContext) {}

// ExitUnitSuffix is called when production unitSuffix is exited.
func (s *BaseArcParserListener) ExitUnitSuffix(ctx *UnitSuffixContext) {}

// EnterPrimitiveType is called when production primitiveType is entered.
func (s *BaseArcParserListener) EnterPrimitiveType(ctx *PrimitiveTypeContext) {}

// ExitPrimitiveType is called when production primitiveType is exited.
func (s *BaseArcParserListener) ExitPrimitiveType(ctx *PrimitiveTypeContext) {}

// EnterNumericType is called when production numericType is entered.
func (s *BaseArcParserListener) EnterNumericType(ctx *NumericTypeContext) {}

// ExitNumericType is called when production numericType is exited.
func (s *BaseArcParserListener) ExitNumericType(ctx *NumericTypeContext) {}

// EnterIntegerType is called when production integerType is entered.
func (s *BaseArcParserListener) EnterIntegerType(ctx *IntegerTypeContext) {}

// ExitIntegerType is called when production integerType is exited.
func (s *BaseArcParserListener) ExitIntegerType(ctx *IntegerTypeContext) {}

// EnterFloatType is called when production floatType is entered.
func (s *BaseArcParserListener) EnterFloatType(ctx *FloatTypeContext) {}

// ExitFloatType is called when production floatType is exited.
func (s *BaseArcParserListener) ExitFloatType(ctx *FloatTypeContext) {}

// EnterChannelType is called when production channelType is entered.
func (s *BaseArcParserListener) EnterChannelType(ctx *ChannelTypeContext) {}

// ExitChannelType is called when production channelType is exited.
func (s *BaseArcParserListener) ExitChannelType(ctx *ChannelTypeContext) {}

// EnterSeriesType is called when production seriesType is entered.
func (s *BaseArcParserListener) EnterSeriesType(ctx *SeriesTypeContext) {}

// ExitSeriesType is called when production seriesType is exited.
func (s *BaseArcParserListener) ExitSeriesType(ctx *SeriesTypeContext) {}

// EnterExpression is called when production expression is entered.
func (s *BaseArcParserListener) EnterExpression(ctx *ExpressionContext) {}

// ExitExpression is called when production expression is exited.
func (s *BaseArcParserListener) ExitExpression(ctx *ExpressionContext) {}

// EnterLogicalOrExpression is called when production logicalOrExpression is entered.
func (s *BaseArcParserListener) EnterLogicalOrExpression(ctx *LogicalOrExpressionContext) {}

// ExitLogicalOrExpression is called when production logicalOrExpression is exited.
func (s *BaseArcParserListener) ExitLogicalOrExpression(ctx *LogicalOrExpressionContext) {}

// EnterLogicalAndExpression is called when production logicalAndExpression is entered.
func (s *BaseArcParserListener) EnterLogicalAndExpression(ctx *LogicalAndExpressionContext) {}

// ExitLogicalAndExpression is called when production logicalAndExpression is exited.
func (s *BaseArcParserListener) ExitLogicalAndExpression(ctx *LogicalAndExpressionContext) {}

// EnterEqualityExpression is called when production equalityExpression is entered.
func (s *BaseArcParserListener) EnterEqualityExpression(ctx *EqualityExpressionContext) {}

// ExitEqualityExpression is called when production equalityExpression is exited.
func (s *BaseArcParserListener) ExitEqualityExpression(ctx *EqualityExpressionContext) {}

// EnterRelationalExpression is called when production relationalExpression is entered.
func (s *BaseArcParserListener) EnterRelationalExpression(ctx *RelationalExpressionContext) {}

// ExitRelationalExpression is called when production relationalExpression is exited.
func (s *BaseArcParserListener) ExitRelationalExpression(ctx *RelationalExpressionContext) {}

// EnterAdditiveExpression is called when production additiveExpression is entered.
func (s *BaseArcParserListener) EnterAdditiveExpression(ctx *AdditiveExpressionContext) {}

// ExitAdditiveExpression is called when production additiveExpression is exited.
func (s *BaseArcParserListener) ExitAdditiveExpression(ctx *AdditiveExpressionContext) {}

// EnterMultiplicativeExpression is called when production multiplicativeExpression is entered.
func (s *BaseArcParserListener) EnterMultiplicativeExpression(ctx *MultiplicativeExpressionContext) {}

// ExitMultiplicativeExpression is called when production multiplicativeExpression is exited.
func (s *BaseArcParserListener) ExitMultiplicativeExpression(ctx *MultiplicativeExpressionContext) {}

// EnterUnaryExpression is called when production unaryExpression is entered.
func (s *BaseArcParserListener) EnterUnaryExpression(ctx *UnaryExpressionContext) {}

// ExitUnaryExpression is called when production unaryExpression is exited.
func (s *BaseArcParserListener) ExitUnaryExpression(ctx *UnaryExpressionContext) {}

// EnterPowerExpression is called when production powerExpression is entered.
func (s *BaseArcParserListener) EnterPowerExpression(ctx *PowerExpressionContext) {}

// ExitPowerExpression is called when production powerExpression is exited.
func (s *BaseArcParserListener) ExitPowerExpression(ctx *PowerExpressionContext) {}

// EnterPostfixExpression is called when production postfixExpression is entered.
func (s *BaseArcParserListener) EnterPostfixExpression(ctx *PostfixExpressionContext) {}

// ExitPostfixExpression is called when production postfixExpression is exited.
func (s *BaseArcParserListener) ExitPostfixExpression(ctx *PostfixExpressionContext) {}

// EnterIndexOrSlice is called when production indexOrSlice is entered.
func (s *BaseArcParserListener) EnterIndexOrSlice(ctx *IndexOrSliceContext) {}

// ExitIndexOrSlice is called when production indexOrSlice is exited.
func (s *BaseArcParserListener) ExitIndexOrSlice(ctx *IndexOrSliceContext) {}

// EnterFunctionCallSuffix is called when production functionCallSuffix is entered.
func (s *BaseArcParserListener) EnterFunctionCallSuffix(ctx *FunctionCallSuffixContext) {}

// ExitFunctionCallSuffix is called when production functionCallSuffix is exited.
func (s *BaseArcParserListener) ExitFunctionCallSuffix(ctx *FunctionCallSuffixContext) {}

// EnterPrimaryExpression is called when production primaryExpression is entered.
func (s *BaseArcParserListener) EnterPrimaryExpression(ctx *PrimaryExpressionContext) {}

// ExitPrimaryExpression is called when production primaryExpression is exited.
func (s *BaseArcParserListener) ExitPrimaryExpression(ctx *PrimaryExpressionContext) {}

// EnterTypeCast is called when production typeCast is entered.
func (s *BaseArcParserListener) EnterTypeCast(ctx *TypeCastContext) {}

// ExitTypeCast is called when production typeCast is exited.
func (s *BaseArcParserListener) ExitTypeCast(ctx *TypeCastContext) {}

// EnterLiteral is called when production literal is entered.
func (s *BaseArcParserListener) EnterLiteral(ctx *LiteralContext) {}

// ExitLiteral is called when production literal is exited.
func (s *BaseArcParserListener) ExitLiteral(ctx *LiteralContext) {}

// EnterNumericLiteral is called when production numericLiteral is entered.
func (s *BaseArcParserListener) EnterNumericLiteral(ctx *NumericLiteralContext) {}

// ExitNumericLiteral is called when production numericLiteral is exited.
func (s *BaseArcParserListener) ExitNumericLiteral(ctx *NumericLiteralContext) {}

// EnterSeriesLiteral is called when production seriesLiteral is entered.
func (s *BaseArcParserListener) EnterSeriesLiteral(ctx *SeriesLiteralContext) {}

// ExitSeriesLiteral is called when production seriesLiteral is exited.
func (s *BaseArcParserListener) ExitSeriesLiteral(ctx *SeriesLiteralContext) {}

// EnterBooleanLiteral is called when production booleanLiteral is entered.
func (s *BaseArcParserListener) EnterBooleanLiteral(ctx *BooleanLiteralContext) {}

// ExitBooleanLiteral is called when production booleanLiteral is exited.
func (s *BaseArcParserListener) ExitBooleanLiteral(ctx *BooleanLiteralContext) {}

// EnterExpressionList is called when production expressionList is entered.
func (s *BaseArcParserListener) EnterExpressionList(ctx *ExpressionListContext) {}

// ExitExpressionList is called when production expressionList is exited.
func (s *BaseArcParserListener) ExitExpressionList(ctx *ExpressionListContext) {}
