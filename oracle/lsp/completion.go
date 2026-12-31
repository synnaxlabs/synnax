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
	"slices"
	"strings"

	xlsp "github.com/synnaxlabs/x/lsp"
	"go.lsp.dev/protocol"
)

// Static completion items for Oracle schema language.
var (
	keywordCompletions = []protocol.CompletionItem{
		{
			Label:  "struct",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Declare a data structure"),
		},
		{
			Label:  "enum",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Declare an enumeration type"),
		},
		{
			Label:  "union",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Declare a discriminated union"),
		},
		{
			Label: "filter",
			Kind:  protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional(
				"Declare the filter tree of a struct or union",
			),
		},
		{
			Label:  "const",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Declare a list of constant values"),
		},
		{
			Label:  "import",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Import another schema file"),
		},
		{
			Label:  "extends",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Inherit fields from another struct"),
		},
		{
			Label:  "map",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Declare a map type: map<K, V>"),
		},
		{
			Label:  "action",
			Kind:   protocol.CompletionItemKindKeyword,
			Detail: protocol.NewOptional("Declare a wire mutation on a struct"),
		},
	}

	primitiveTypeCompletions = []protocol.CompletionItem{
		{
			Label:  "uuid",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("UUID type"),
		},
		{
			Label:  "string",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("String type"),
		},
		{
			Label:  "bool",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("Boolean type"),
		},
		{
			Label:  "int8",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("8-bit signed integer"),
		},
		{
			Label:  "int16",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("16-bit signed integer"),
		},
		{
			Label:  "int32",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("32-bit signed integer"),
		},
		{
			Label:  "int64",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("64-bit signed integer"),
		},
		{
			Label:  "uint8",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("8-bit unsigned integer"),
		},
		{
			Label:  "uint16",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("16-bit unsigned integer"),
		},
		{
			Label:  "uint32",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("32-bit unsigned integer"),
		},
		{
			Label:  "uint64",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("64-bit unsigned integer"),
		},
		{
			Label:  "float32",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("32-bit floating-point number"),
		},
		{
			Label:  "float64",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("64-bit floating-point number"),
		},
		{
			Label:  "record",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("Record type (untyped key-value map)"),
		},
		{
			Label:  "bytes",
			Kind:   protocol.CompletionItemKindClass,
			Detail: protocol.NewOptional("Byte array type"),
		},
	}

	domainNameCompletions = []protocol.CompletionItem{
		{
			Label:  "doc",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Documentation for the declaration"),
		},
		{
			Label:  "key",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Marks the primary key field, or a key type"),
		},
		{
			Label:  "validate",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Validation constraints"),
		},
		{
			Label:  "filter",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Retrieve requests can filter on the field"),
		},
		{
			Label:  "resource",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Resource type"),
		},
		{
			Label:  "create",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Generate a create endpoint"),
		},
		{
			Label:  "retrieve",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Generate a retrieve endpoint"),
		},
		{
			Label:  "search",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Retrieve requests can search the field"),
		},
		{
			Label:  "sensitive",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("The field holds a secret, which errors hide"),
		},
		{
			Label:  "patch",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Path actions can edit the field"),
		},
		{
			Label:  "index",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Index configuration for the field"),
		},
		{
			Label:  "ref",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("The field holds the keys of other resources"),
		},
		{
			Label:  "group",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Which groups can hold the record"),
		},
		{
			Label:  "response",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Record type of a filter's response"),
		},
		{
			Label: "include",
			Kind:  protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional(
				"Retrieve requests can ask the Core to fill the field",
			),
		},
		{
			Label:  "request",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("An option of a filter's retrieve"),
		},
		{
			Label:  "go",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Go output configuration"),
		},
		{
			Label:  "ts",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("TypeScript output configuration"),
		},
		{
			Label:  "py",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Python output configuration"),
		},
		{
			Label:  "cpp",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("C++ output configuration"),
		},
		{
			Label:  "pb",
			Kind:   protocol.CompletionItemKindProperty,
			Detail: protocol.NewOptional("Protobuf output configuration"),
		},
	}

	validateExpressionCompletions = []protocol.CompletionItem{
		{
			Label:  "required",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Field must be set"),
		},
		{
			Label:  "skip",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Skip validation for this field"),
		},
		{
			Label:  "min_length",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Minimum string length or list items"),
		},
		{
			Label:  "increasing",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Each list item exceeds the one before"),
		},
		{
			Label:  "max_length",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Maximum string length"),
		},
		{
			Label:  "max_samples_per_read",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Most samples in one read of a read config"),
		},
		{
			Label: "lte",
			Kind:  protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional(
				"Refuse a number field above another field on a save",
			),
		},
		{
			Label:  "max_bytes",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Maximum UTF-8 byte length of a string"),
		},
		{
			Label:  "unique",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("No two list items share this field"),
		},
		{
			Label:  "min",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Minimum numeric value"),
		},
		{
			Label:  "gt",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Exclusive minimum numeric value"),
		},
		{
			Label:  "max",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Maximum numeric value"),
		},
		{
			Label:  "pattern",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Regex pattern constraint"),
		},
		{
			Label: "multiple_of",
			Kind:  protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional(
				"Integer or TimeSpan must be a multiple of this step",
			),
		},
		{
			Label:  "finite",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Refuse NaN and infinite floats"),
		},
		{
			Label:  "non_nil",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Refuse the nil UUID, also when optional"),
		},
	}

	outputExpressionCompletions = []protocol.CompletionItem{
		{
			Label:  "output",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Output path for generated code"),
		},
		{
			Label:  "omit",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Leave a type or field out of the language"),
		},
	}

	goExpressionCompletions = append(
		slices.Clone(outputExpressionCompletions),
		protocol.CompletionItem{
			Label:  "marshal",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Generate a codec, or omit a field from it"),
		},
		protocol.CompletionItem{
			Label:  "wire",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Omit a field from JSON and msgpack"),
		},
		protocol.CompletionItem{
			Label: "imex",
			Kind:  protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional(
				"Export a type, or omit a field from its file",
			),
		},
		protocol.CompletionItem{
			Label:  "to_any",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Generate ToAny on a generic struct"),
		},
		protocol.CompletionItem{
			Label:  "request_output",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Output path for a filter's retrieve request"),
		},
	)

	resourceExpressionCompletions = []protocol.CompletionItem{
		{
			Label:  "type",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Resource type name"),
		},
	}

	tsExpressionCompletions = []protocol.CompletionItem{
		{
			Label:  "output",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Output path for generated code"),
		},
		{
			Label:  "omit",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Leave a type or field out of the language"),
		},
		{
			Label:  "use_input",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Use z.input instead of z.infer for type"),
		},
		{
			Label:  "name",
			Kind:   protocol.CompletionItemKindValue,
			Detail: protocol.NewOptional("Override generated type/schema name"),
		},
	}
)

// Completion handles completion requests.
func (s *Server) Completion(
	_ context.Context,
	params *protocol.CompletionParams,
) (protocol.CompletionResult, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return &protocol.CompletionList{Items: []protocol.CompletionItem{}}, nil
	}

	lines := strings.Split(doc.Content, "\n")
	if int(params.Position.Line) >= len(lines) {
		return &protocol.CompletionList{Items: []protocol.CompletionItem{}}, nil
	}
	line := lines[params.Position.Line]
	linePrefix := line[:xlsp.CharacterToByte(line, params.Position.Character)]

	items := getCompletionsForContext(linePrefix)

	prefix := extractPrefix(linePrefix)
	if prefix != "" {
		filtered := make([]protocol.CompletionItem, 0)
		for _, item := range items {
			if strings.HasPrefix(strings.ToLower(item.Label), strings.ToLower(prefix)) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}

	return &protocol.CompletionList{IsIncomplete: false, Items: items}, nil
}

func getCompletionsForContext(linePrefix string) []protocol.CompletionItem {
	trimmed := strings.TrimLeft(linePrefix, " \t")
	if _, rest, ok := strings.CutLast(trimmed, "@"); ok {
		switch {
		case strings.HasPrefix(rest, "validate "):
			return validateExpressionCompletions
		case strings.HasPrefix(rest, "ts "):
			return tsExpressionCompletions
		case strings.HasPrefix(rest, "resource "):
			return resourceExpressionCompletions
		case strings.HasPrefix(rest, "go "):
			return goExpressionCompletions
		case strings.HasPrefix(rest, "py "),
			strings.HasPrefix(rest, "cpp "),
			strings.HasPrefix(rest, "pb "):
			return outputExpressionCompletions
		default:
			return domainNameCompletions
		}
	}
	if strings.TrimSpace(trimmed) == "" {
		return keywordCompletions
	}
	return slices.Concat(keywordCompletions, primitiveTypeCompletions)
}

func extractPrefix(linePrefix string) string {
	for i := len(linePrefix) - 1; i >= 0; i-- {
		ch := linePrefix[i]
		if ch == ' ' || ch == '\t' || ch == '{' || ch == '}' || ch == '[' ||
			ch == ']' || ch == '@' {
			return linePrefix[i+1:]
		}
	}
	return linePrefix
}
