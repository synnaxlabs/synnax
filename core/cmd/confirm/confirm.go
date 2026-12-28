// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package confirm asks the user of a command whether to go on.
package confirm

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// errNoTerminal refuses a change that no terminal can confirm and no --yes allows.
var errNoTerminal = errors.Wrap(
	validate.ErrValidation,
	"no terminal to confirm: run the command again with --yes",
)

// errNoAnswer refuses a change when the input ends before an answer, as /dev/null
// does.
var errNoAnswer = errors.Wrap(
	validate.ErrValidation,
	"the input ended with no answer: answer on a terminal, or run the command again "+
		"with --yes",
)

// Ask reports whether to go on: when yes is true, or when the answer to question that
// it reads from in is yes. yes is the --yes flag of the command, and the errors name
// it. Ask returns an error wrapping validate.ErrValidation when in is a file that is
// not a terminal, or when it ends with no answer.
func Ask(in io.Reader, w io.Writer, yes bool, question string) (bool, error) {
	switch {
	case yes:
		return true, nil
	case !terminal(in):
		return false, errNoTerminal
	}
	return ask(in, w, question)
}

// terminal reports whether in can answer the question: a file only when it is a
// terminal, and any other reader.
func terminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return true
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// ask asks question on w, and reports whether the answer that it reads from in is yes.
// It refuses an input that ends with no answer.
func ask(in io.Reader, w io.Writer, question string) (bool, error) {
	if _, err := fmt.Fprint(w, "\n"+question+" [y/N] "); err != nil {
		return false, err
	}
	answer, err := bufio.NewReader(in).ReadString('\n')
	if errors.Is(err, io.EOF) && answer == "" {
		return false, errNoAnswer
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}
