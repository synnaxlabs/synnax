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

// A complete Visitor for a parse tree produced by ArcParser.
type ArcParserVisitor interface {
	antlr.ParseTreeVisitor

	// Visit a parse tree produced by ArcParser#program.
	VisitProgram(ctx *ProgramContext) interface{}

	// Visit a parse tree produced by ArcParser#topLevelItem.
	VisitTopLevelItem(ctx *TopLevelItemContext) interface{}

	// Visit a parse tree produced by ArcParser#importStatement.
	VisitImportStatement(ctx *ImportStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#importItem.
	VisitImportItem(ctx *ImportItemContext) interface{}

	// Visit a parse tree produced by ArcParser#importPath.
	VisitImportPath(ctx *ImportPathContext) interface{}

	// Visit a parse tree produced by ArcParser#importPathHead.
	VisitImportPathHead(ctx *ImportPathHeadContext) interface{}

	// Visit a parse tree produced by ArcParser#authorityBlock.
	VisitAuthorityBlock(ctx *AuthorityBlockContext) interface{}

	// Visit a parse tree produced by ArcParser#authorityEntry.
	VisitAuthorityEntry(ctx *AuthorityEntryContext) interface{}

	// Visit a parse tree produced by ArcParser#functionDeclaration.
	VisitFunctionDeclaration(ctx *FunctionDeclarationContext) interface{}

	// Visit a parse tree produced by ArcParser#triggerList.
	VisitTriggerList(ctx *TriggerListContext) interface{}

	// Visit a parse tree produced by ArcParser#trigger.
	VisitTrigger(ctx *TriggerContext) interface{}

	// Visit a parse tree produced by ArcParser#outputType.
	VisitOutputType(ctx *OutputTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#multiOutputBlock.
	VisitMultiOutputBlock(ctx *MultiOutputBlockContext) interface{}

	// Visit a parse tree produced by ArcParser#namedOutput.
	VisitNamedOutput(ctx *NamedOutputContext) interface{}

	// Visit a parse tree produced by ArcParser#inputList.
	VisitInputList(ctx *InputListContext) interface{}

	// Visit a parse tree produced by ArcParser#input.
	VisitInput(ctx *InputContext) interface{}

	// Visit a parse tree produced by ArcParser#structType.
	VisitStructType(ctx *StructTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#bodyType.
	VisitBodyType(ctx *BodyTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#memberList.
	VisitMemberList(ctx *MemberListContext) interface{}

	// Visit a parse tree produced by ArcParser#memberType.
	VisitMemberType(ctx *MemberTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#structDeclaration.
	VisitStructDeclaration(ctx *StructDeclarationContext) interface{}

	// Visit a parse tree produced by ArcParser#structField.
	VisitStructField(ctx *StructFieldContext) interface{}

	// Visit a parse tree produced by ArcParser#structValue.
	VisitStructValue(ctx *StructValueContext) interface{}

	// Visit a parse tree produced by ArcParser#structFieldValue.
	VisitStructFieldValue(ctx *StructFieldValueContext) interface{}

	// Visit a parse tree produced by ArcParser#sequenceDeclaration.
	VisitSequenceDeclaration(ctx *SequenceDeclarationContext) interface{}

	// Visit a parse tree produced by ArcParser#stageDeclaration.
	VisitStageDeclaration(ctx *StageDeclarationContext) interface{}

	// Visit a parse tree produced by ArcParser#body.
	VisitBody(ctx *BodyContext) interface{}

	// Visit a parse tree produced by ArcParser#bodyItem.
	VisitBodyItem(ctx *BodyItemContext) interface{}

	// Visit a parse tree produced by ArcParser#singleInvocation.
	VisitSingleInvocation(ctx *SingleInvocationContext) interface{}

	// Visit a parse tree produced by ArcParser#flowStatement.
	VisitFlowStatement(ctx *FlowStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#flowOperator.
	VisitFlowOperator(ctx *FlowOperatorContext) interface{}

	// Visit a parse tree produced by ArcParser#routingTable.
	VisitRoutingTable(ctx *RoutingTableContext) interface{}

	// Visit a parse tree produced by ArcParser#routingEntry.
	VisitRoutingEntry(ctx *RoutingEntryContext) interface{}

	// Visit a parse tree produced by ArcParser#routingKey.
	VisitRoutingKey(ctx *RoutingKeyContext) interface{}

	// Visit a parse tree produced by ArcParser#flowNode.
	VisitFlowNode(ctx *FlowNodeContext) interface{}

	// Visit a parse tree produced by ArcParser#identifier.
	VisitIdentifier(ctx *IdentifierContext) interface{}

	// Visit a parse tree produced by ArcParser#function.
	VisitFunction(ctx *FunctionContext) interface{}

	// Visit a parse tree produced by ArcParser#memberPath.
	VisitMemberPath(ctx *MemberPathContext) interface{}

	// Visit a parse tree produced by ArcParser#qualifiedIdentifier.
	VisitQualifiedIdentifier(ctx *QualifiedIdentifierContext) interface{}

	// Visit a parse tree produced by ArcParser#inputValues.
	VisitInputValues(ctx *InputValuesContext) interface{}

	// Visit a parse tree produced by ArcParser#namedInputValues.
	VisitNamedInputValues(ctx *NamedInputValuesContext) interface{}

	// Visit a parse tree produced by ArcParser#namedInputValue.
	VisitNamedInputValue(ctx *NamedInputValueContext) interface{}

	// Visit a parse tree produced by ArcParser#anonymousInputValues.
	VisitAnonymousInputValues(ctx *AnonymousInputValuesContext) interface{}

	// Visit a parse tree produced by ArcParser#argumentList.
	VisitArgumentList(ctx *ArgumentListContext) interface{}

	// Visit a parse tree produced by ArcParser#block.
	VisitBlock(ctx *BlockContext) interface{}

	// Visit a parse tree produced by ArcParser#statement.
	VisitStatement(ctx *StatementContext) interface{}

	// Visit a parse tree produced by ArcParser#variableDeclaration.
	VisitVariableDeclaration(ctx *VariableDeclarationContext) interface{}

	// Visit a parse tree produced by ArcParser#localVariable.
	VisitLocalVariable(ctx *LocalVariableContext) interface{}

	// Visit a parse tree produced by ArcParser#variableBody.
	VisitVariableBody(ctx *VariableBodyContext) interface{}

	// Visit a parse tree produced by ArcParser#statefulVariable.
	VisitStatefulVariable(ctx *StatefulVariableContext) interface{}

	// Visit a parse tree produced by ArcParser#assignment.
	VisitAssignment(ctx *AssignmentContext) interface{}

	// Visit a parse tree produced by ArcParser#compoundOp.
	VisitCompoundOp(ctx *CompoundOpContext) interface{}

	// Visit a parse tree produced by ArcParser#ifStatement.
	VisitIfStatement(ctx *IfStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#elseIfClause.
	VisitElseIfClause(ctx *ElseIfClauseContext) interface{}

	// Visit a parse tree produced by ArcParser#elseClause.
	VisitElseClause(ctx *ElseClauseContext) interface{}

	// Visit a parse tree produced by ArcParser#forStatement.
	VisitForStatement(ctx *ForStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#forClause.
	VisitForClause(ctx *ForClauseContext) interface{}

	// Visit a parse tree produced by ArcParser#breakStatement.
	VisitBreakStatement(ctx *BreakStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#continueStatement.
	VisitContinueStatement(ctx *ContinueStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#returnStatement.
	VisitReturnStatement(ctx *ReturnStatementContext) interface{}

	// Visit a parse tree produced by ArcParser#type.
	VisitType(ctx *TypeContext) interface{}

	// Visit a parse tree produced by ArcParser#unitSuffix.
	VisitUnitSuffix(ctx *UnitSuffixContext) interface{}

	// Visit a parse tree produced by ArcParser#primitiveType.
	VisitPrimitiveType(ctx *PrimitiveTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#numericType.
	VisitNumericType(ctx *NumericTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#integerType.
	VisitIntegerType(ctx *IntegerTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#floatType.
	VisitFloatType(ctx *FloatTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#channelType.
	VisitChannelType(ctx *ChannelTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#seriesType.
	VisitSeriesType(ctx *SeriesTypeContext) interface{}

	// Visit a parse tree produced by ArcParser#expression.
	VisitExpression(ctx *ExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#logicalOrExpression.
	VisitLogicalOrExpression(ctx *LogicalOrExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#logicalAndExpression.
	VisitLogicalAndExpression(ctx *LogicalAndExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#equalityExpression.
	VisitEqualityExpression(ctx *EqualityExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#relationalExpression.
	VisitRelationalExpression(ctx *RelationalExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#additiveExpression.
	VisitAdditiveExpression(ctx *AdditiveExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#multiplicativeExpression.
	VisitMultiplicativeExpression(ctx *MultiplicativeExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#unaryExpression.
	VisitUnaryExpression(ctx *UnaryExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#powerExpression.
	VisitPowerExpression(ctx *PowerExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#postfixExpression.
	VisitPostfixExpression(ctx *PostfixExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#indexOrSlice.
	VisitIndexOrSlice(ctx *IndexOrSliceContext) interface{}

	// Visit a parse tree produced by ArcParser#functionCallSuffix.
	VisitFunctionCallSuffix(ctx *FunctionCallSuffixContext) interface{}

	// Visit a parse tree produced by ArcParser#primaryExpression.
	VisitPrimaryExpression(ctx *PrimaryExpressionContext) interface{}

	// Visit a parse tree produced by ArcParser#typeCast.
	VisitTypeCast(ctx *TypeCastContext) interface{}

	// Visit a parse tree produced by ArcParser#literal.
	VisitLiteral(ctx *LiteralContext) interface{}

	// Visit a parse tree produced by ArcParser#numericLiteral.
	VisitNumericLiteral(ctx *NumericLiteralContext) interface{}

	// Visit a parse tree produced by ArcParser#seriesLiteral.
	VisitSeriesLiteral(ctx *SeriesLiteralContext) interface{}

	// Visit a parse tree produced by ArcParser#booleanLiteral.
	VisitBooleanLiteral(ctx *BooleanLiteralContext) interface{}

	// Visit a parse tree produced by ArcParser#expressionList.
	VisitExpressionList(ctx *ExpressionListContext) interface{}
}
