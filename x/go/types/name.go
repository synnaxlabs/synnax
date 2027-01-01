// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"reflect"
	"strings"

	"github.com/synnaxlabs/x/pluralize"
)

// CustomTypeName is an interface that allows types to provide their own custom type
// name. Types implementing this interface will return their custom name instead of the
// reflection-based name.
type CustomTypeName interface {
	// CustomTypeName returns the custom name of the type.
	CustomTypeName() string
}

// Name returns the type name of T. If T implements CustomTypeName interface, it returns
// the custom name. Otherwise, it returns the Go type name using reflection. For a
// pointer type *E, it returns the name of E.
func Name[T any]() string {
	typ := reflect.TypeFor[T]()
	if typ.Kind() == reflect.Pointer {
		return elemName(typ.Elem())
	}
	var t T
	if ct, ok := any(t).(CustomTypeName); ok {
		return ct.CustomTypeName()
	}
	if n := typ.Name(); n != "" {
		return n
	}
	return typ.String()
}

var customTypeNameType = reflect.TypeFor[CustomTypeName]()

// elemName is Name for the element type of a pointer. It reads CustomTypeName from a
// zero value of typ, never from a nil pointer.
func elemName(typ reflect.Type) string {
	if typ.Implements(customTypeNameType) {
		ct, ok := reflect.TypeAssert[CustomTypeName](reflect.Zero(typ))
		if ok {
			return ct.CustomTypeName()
		}
	}
	if n := typ.Name(); n != "" {
		return n
	}
	return typ.String()
}

// PluralName returns the plural form of the type name for T.
func PluralName[T any]() string {
	return pluralize.String(Name[T]())
}

// PackageName extracts the package name from a reflect.Type. It returns the last
// component of the package path, which is typically the package name. For example,
// given a type from "github.com/user/project/pkg", it returns "pkg". If the type has no
// package path, it returns an empty string.
func PackageName(t reflect.Type) string {
	pkgPath := t.PkgPath()
	return pkgPath[strings.LastIndexByte(pkgPath, '/')+1:]
}
