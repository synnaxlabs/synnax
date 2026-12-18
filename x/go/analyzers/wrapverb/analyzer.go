// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package wrapverb provides an analyzer that checks how calls to the errors package
// format their messages.
package wrapverb

import (
	"go/ast"
	"go/constant"
	"go/types"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/x/set"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// Analyzer reports each error argument of errors.Newf not formatted with %w, and each
// message of errors.New or errors.Wrap built with fmt.Sprintf or fmt.Sprint.
var Analyzer = &analysis.Analyzer{
	Name: "wrapverb",
	Doc: `checks how calls to github.com/synnaxlabs/x/errors format their messages.

errors.Newf makes a %w argument the cause of the new error. A %v or %s argument is only
a secondary error, so errors.Is and errors.As do not find it. Use %w when the argument
is a cause. Pass err.Error() when it is only a message.

errors.New(fmt.Sprintf(format, args...)) and errors.Wrap(err, fmt.Sprintf(format,
args...)) are errors.Newf(format, args...) and errors.Wrapf(err, format, args...) with
an extra step. The same applies to fmt.Sprint. The analyzer suggests the formatting
form. The %w rule then checks a new errors.Newf. It does not check errors.Wrapf, which
keeps err as the cause and makes each error argument a secondary error, even with %w.`,
	Run: run,
}

const errorsPath = "github.com/synnaxlabs/x/errors"

var errorType = errorInterface()

// allowedVerbs are %w and the verbs that do not print the error's text.
var allowedVerbs = set.New('w', 'T', 'p')

func errorInterface() *types.Interface {
	i, ok := types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	if !ok {
		panic("the universe error type is not an interface")
	}
	return i
}

func run(pass *analysis.Pass) (any, error) {
	var err error
	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && err == nil {
				err = check(pass, call)
			}
			return err == nil
		})
	}
	return nil, err
}

func check(pass *analysis.Pass, call *ast.CallExpr) error {
	fn := typeutil.StaticCallee(pass.TypesInfo, call)
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != errorsPath {
		return nil
	}
	if _, ok := formatForms[fn.Name()]; ok {
		return checkSprint(pass, call, fn.Name())
	}
	if fn.Name() == "Newf" {
		checkVerbs(pass, call)
	}
	return nil
}

func checkVerbs(pass *analysis.Pass, call *ast.CallExpr) {
	if len(call.Args) == 0 || call.Ellipsis.IsValid() {
		return
	}
	value := pass.TypesInfo.Types[call.Args[0]].Value
	if value == nil || value.Kind() != constant.String {
		return
	}
	args := call.Args[1:]
	for i, verb := range verbs(constant.StringVal(value), len(args)) {
		t := pass.TypesInfo.TypeOf(args[i])
		if allowedVerbs.Contains(verb) || t == nil || !types.Implements(t, errorType) {
			continue
		}
		pass.Report(analysis.Diagnostic{
			Pos: args[i].Pos(),
			End: args[i].End(),
			Message: "error formatted with %" + string(verb) +
				" is not a cause; use %w, or pass .Error() for a message",
		})
	}
}

// verbs maps each argument index to the verb that formats it, following the rules of
// fmt. An argument that some directive formats with %w maps to 'w'. verbs stops at the
// first malformed explicit argument index.
func verbs(format string, nargs int) map[int]rune {
	result := make(map[int]rune)
	use := func(arg int, verb rune) {
		if result[arg] != 'w' {
			result[arg] = verb
		}
	}
	argNum := 0
	for i := 0; i < len(format); {
		next := strings.IndexByte(format[i:], '%')
		if next < 0 {
			break
		}
		i += next + 1
		i += len(format[i:]) - len(strings.TrimLeft(format[i:], "#0+- "))
		var ok bool
		if argNum, i, ok = argIndex(format, i, argNum, nargs); !ok {
			return result
		}
		if i < len(format) && format[i] == '*' {
			i++
			argNum++
		} else {
			i = skipDigits(format, i)
		}
		if i < len(format) && format[i] == '.' {
			i++
			if argNum, i, ok = argIndex(format, i, argNum, nargs); !ok {
				return result
			}
			if i < len(format) && format[i] == '*' {
				i++
				argNum++
			} else {
				i = skipDigits(format, i)
			}
		}
		if argNum, i, ok = argIndex(format, i, argNum, nargs); !ok {
			return result
		}
		if i >= len(format) {
			break
		}
		verb, size := utf8.DecodeRuneInString(format[i:])
		i += size
		if verb == '%' {
			continue
		}
		if argNum < nargs {
			use(argNum, verb)
		}
		argNum++
	}
	return result
}

// argIndex parses an explicit argument index such as [2] at format[i]. It returns the
// zero-based argument number and the position after the index, or argNum and i
// unchanged when no index is present. ok is false for a malformed or out-of-range
// index.
func argIndex(format string, i, argNum, nargs int) (int, int, bool) {
	if i >= len(format) || format[i] != '[' {
		return argNum, i, true
	}
	end := strings.IndexByte(format[i:], ']')
	if end < 0 {
		return argNum, i, false
	}
	n, err := strconv.Atoi(format[i+1 : i+end])
	if err != nil || n < 1 || n > nargs {
		return argNum, i, false
	}
	return n - 1, i + end + 1, true
}

func skipDigits(format string, i int) int {
	for i < len(format) && format[i] >= '0' && format[i] <= '9' {
		i++
	}
	return i
}
