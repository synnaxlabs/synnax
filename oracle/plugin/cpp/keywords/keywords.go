// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package keywords escapes identifiers that collide with C++ keywords, so the C++
// plugins emit valid code.
package keywords

import "github.com/synnaxlabs/x/set"

var reserved = set.New(
	"alignas", "alignof", "and", "and_eq", "asm",
	"auto", "bitand", "bitor", "bool", "break",
	"case", "catch", "char", "char16_t", "char32_t",
	"class", "compl", "const", "constexpr", "const_cast",
	"continue", "decltype", "default", "delete", "do",
	"double", "dynamic_cast", "else", "enum", "explicit",
	"export", "extern", "false", "float", "for",
	"friend", "goto", "if", "inline", "int",
	"long", "mutable", "namespace", "new", "noexcept",
	"not", "not_eq", "nullptr", "operator", "or",
	"or_eq", "private", "protected", "public", "register",
	"reinterpret_cast", "return", "short", "signed",
	"sizeof", "static", "static_assert", "static_cast",
	"struct", "switch", "template", "this", "thread_local",
	"throw", "true", "try", "typedef", "typeid",
	"typename", "union", "unsigned", "using", "virtual",
	"void", "volatile", "wchar_t", "while", "xor",
	"xor_eq",
	// C++20 additions.
	"char8_t", "concept", "consteval", "constinit", "co_await",
	"co_return", "co_yield", "requires",
)

// macros are Windows SDK macros that would expand a generated identifier with the same
// name.
var macros = set.New(
	// winbase.h serial port parity capabilities.
	"PARITY_NONE", "PARITY_ODD", "PARITY_EVEN", "PARITY_MARK", "PARITY_SPACE",
)

// Escape appends an underscore suffix to names that collide with C++ reserved keywords
// or Windows SDK macros.
func Escape(name string) string {
	if reserved.Contains(name) || macros.Contains(name) {
		return name + "_"
	}
	return name
}
