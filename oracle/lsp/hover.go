// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp

import (
	"context"
	"strings"

	xlsp "github.com/synnaxlabs/x/lsp"
	"go.lsp.dev/protocol"
)

var hoverDocs = map[string]string{
	"struct": "**struct**\n\nDeclares a data structure.\n\n```oracle\n" +
		"User struct {\n    key  uuid   @key\n    name string\n}\n```",
	"enum": "**enum**\n\nDeclares an enumeration type with integer or string " +
		"values.\n\n```oracle\nStatus enum {\n    active   = 1\n    " +
		"inactive = 2\n}\n```",
	"union": "**union**\n\nDeclares a discriminated union: a closed set of " +
		"struct variants distinguished by a shared discriminator field.",
	"import": "**import**\n\nImports another schema file.\n\n```oracle\n" +
		"import \"schemas/synnax/label\"\n```",
	"extends": "**extends**\n\nInherits the fields of another struct.",
	"action": "**action**\n\nDeclares a wire mutation on a struct. Actions are " +
		"never persisted.",
	"filter": "**filter**\n\nDeclares the filter tree of a struct or union.\n\n" +
		"```oracle\nWhere filter Range {\n    name\n    labels uuid[]\n}\n```",
	"const": "**const**\n\nDeclares a list of values that every language shares." +
		"\n\n```oracle\nUnits const Unit[] = [\n    { symbol = \"psi\", " +
		"factor = 6894.757293168362 }\n]\n```",

	"uuid":    "**uuid**\n\nUniversally unique identifier (128-bit).",
	"string":  "**string**\n\nUTF-8 encoded text.",
	"bool":    "**bool**\n\nBoolean value: `1` or `0`.",
	"int8":    "**int8**\n\n8-bit signed integer. Range: -128 to 127.",
	"int16":   "**int16**\n\n16-bit signed integer. Range: -32,768 to 32,767.",
	"int32":   "**int32**\n\n32-bit signed integer. Range: -2^31 to 2^31-1.",
	"int64":   "**int64**\n\n64-bit signed integer. Range: -2^63 to 2^63-1.",
	"uint8":   "**uint8**\n\n8-bit unsigned integer. Range: 0 to 255.",
	"uint12":  "**uint12**\n\n12-bit unsigned integer carried in a uint16.",
	"uint16":  "**uint16**\n\n16-bit unsigned integer. Range: 0 to 65,535.",
	"uint20":  "**uint20**\n\n20-bit unsigned integer carried in a uint32.",
	"uint32":  "**uint32**\n\n32-bit unsigned integer. Range: 0 to 2^32-1.",
	"uint64":  "**uint64**\n\n64-bit unsigned integer. Range: 0 to 2^64-1.",
	"float32": "**float32**\n\n32-bit IEEE 754 floating-point number.",
	"float64": "**float64**\n\n64-bit IEEE 754 floating-point number.",
	"record":  "**record**\n\nUntyped key-value record (map of string to any).",
	"bytes":   "**bytes**\n\nByte array / binary data.",

	"@key": "**@key**\n\nMarks the field as the struct's primary key. On a distinct " +
		"type, such as `Key uint32`, marks a key type, which filters select by value.",
	"@doc": "**@doc**\n\nDocumentation for the declaration.\n\nUse " +
		"`@doc value \"...\"` on fields and declarations.",
	"@validate": "**@validate**\n\nValidation constraints.\n\nExpressions: " +
		"`required`, `skip`, `min_length`, `max_length`, `max_bytes`, `min`, " +
		"`gt`, `max`, `multiple_of`, `pattern`, `finite`, `unique`",
	"@filter": "**@filter**\n\nRetrieve requests can filter on this field.",
	"@search": "**@search**\n\nRetrieve requests can search the text of this field." +
		"\n\nExpressions: `secondary` (its matches rank below the other @search fields)",
	"@request": "**@request**\n\nAdds a retrieve option to a filter's request: an " +
		"optional value of the type, or a bool that is false by default when the " +
		"option names no type.\n\nUse `@request <name> [<Type>] \"<doc>\"`.",
	"@response": "**@response**\n\nSets the record type of a filter's retrieve " +
		"response.\n\nUse `@response type <Type>`.",
	"@include": "**@include**\n\nRetrieve requests can ask the Core to fill this " +
		"field.",
	"@index": "**@index**\n\nIndex configuration for the field.\n\n" +
		"Expressions: `lookup`, `sorted`, `then`, `unique`",
	"@ref": "**@ref**\n\nThe field holds the keys of other resources.\n\n" +
		"Expressions: `on_delete cascade|restrict|detach|inline|weak` (required), " +
		"`kind place|use` (required), `types` (required for resource IDs), " +
		"`owner` (the target owns the record), `unique`, `acyclic`, " +
		"`same <field>` (the target has the same value in that field as the record), " +
		"`direction read|write`. A `@ref` with only a `direction` sets it for the " +
		"references below the field.",
	"@resource": "**@resource**\n\nResource type.\n\nUse `@resource type \"name\"`.",
	"@go": "**@go**\n\nGo output configuration.\n\nUse `output \"path\"` " +
		"to set the output directory; `marshal` to generate a codec; " +
		"`migrate` to generate migrations; `request_output \"path\"` to place " +
		"a filter's retrieve request.",
	"@ts": "**@ts**\n\nTypeScript output configuration.\n\nExpressions:\n- " +
		"`output \"path\"` - Output directory\n- `use_input` - Use `z.input` " +
		"instead of `z.infer`\n- `name \"TypeName\"` - Override the " +
		"generated name",
	"@py":  "**@py**\n\nPython output configuration.",
	"@cpp": "**@cpp**\n\nC++ output configuration.",
	"@pb":  "**@pb**\n\nProtobuf output configuration.",

	"required": "**required**\n\nField must be set.",
	"skip":     "**skip**\n\nSkip validation for this field.",
	"non_nil": "**non_nil**\n\nA UUID field must not be the nil UUID. An optional " +
		"field is checked when it is present.",
	"min_length": "**min_length** *value*\n\nMinimum string length, or minimum " +
		"number of items of a list.",
	"increasing": "**increasing** *[field]*\n\nEach item of a list is greater than " +
		"the item before it, compared by the named field of a struct item.",
	"max_length": "**max_length** *value*\n\nMaximum string length.",
	"max_samples_per_read": "**max_samples_per_read** *max sample_rate stream_rate " +
		"items [if|unless flag]*\n\nOne read holds floor(sample_rate / stream_rate) " +
		"samples of each item that counts, and of one item when none does. The total " +
		"must be at most max. An item counts if its bool flag is true, or unless it is.",
	"lte": "**lte** *field*\n\nA save refuses a number field above the named field. A " +
		"parse with only one of the two moves the default of the other to fit.",
	"max_bytes": "**max_bytes** *value*\n\nMaximum UTF-8 byte length of a string.",
	"multiple_of": "**multiple_of** *value*\n\nAn integer or a telem.TimeSpan must be " +
		"a whole multiple of this positive step. A telem.TimeSpan step may be a " +
		"duration, such as 1s.",
	"unique": "**unique**\n\nOn `@validate unique field`: no two items of a list " +
		"share the value of this field of the item. On `@index unique`: no two " +
		"records hold the same value, and a record without a value holds none.",
	"pattern": "**pattern** *\"regex\"*\n\nRegex pattern constraint.",
	"use_input": "**use_input**\n\nUse `z.input` instead of `z.infer` for the " +
		"generated TypeScript type.",
	"name":   "**name** *\"TypeName\"*\n\nOverride the generated type name.",
	"lookup": "**lookup**\n\nLookup index for exact-match queries.",
	"sorted": "**sorted**\n\nSorted index for range queries. On a struct, list the " +
		"sub-fields to sort by. On an enum, list the members in order.",
	"then": "**then** *field*\n\nThe text field that orders records with the same " +
		"enum member in a sorted index.",
	"fallback": "**fallback** *field*\n\nThe text field whose value a sorted index " +
		"holds for a record whose own value is empty.",
	"output": "**output** *\"path\"*\n\nOutput path for generated code.",
	"request_output": "**request_output** *\"path\"*\n\nOutput path for a " +
		"filter's retrieve request and response.",
}

func (s *Server) Hover(
	_ context.Context,
	params *protocol.HoverParams,
) (*protocol.Hover, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	word := getWordAtPosition(doc.Content, params.Position)
	if word == "" {
		return nil, nil
	}

	if docStr, ok := hoverDocs[word]; ok {
		return &protocol.Hover{
			Contents: &protocol.MarkupContent{
				Kind:  protocol.MarkupKindMarkdown,
				Value: docStr,
			},
		}, nil
	}

	return nil, nil
}

func getWordAtPosition(content string, pos protocol.Position) string {
	lines := strings.Split(content, "\n")
	if int(pos.Line) >= len(lines) {
		return ""
	}
	line := lines[pos.Line]
	col := xlsp.CharacterToByte(line, pos.Character)

	start := col
	for start > 0 && isWordChar(line[start-1]) {
		start--
	}
	end := col
	for end < len(line) && isWordChar(line[end]) {
		end++
	}

	// A namespace, such as filter in filter.String, has no doc.
	if start == end || (end < len(line) && line[end] == '.') {
		return ""
	}
	// A domain name keeps its sigil, so @filter and the filter keyword differ.
	if start > 0 && line[start-1] == '@' {
		start--
	}
	return line[start:end]
}

func isWordChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') || ch == '_'
}
