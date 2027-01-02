// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { flushSync } from "react-dom";

interface Form {
  validate: () => boolean;
}

/**
 * Validates a form that the visitor submits. When it fails, focus moves to the first
 * field with an error, so a screen reader reads the field and its message.
 */
export const validate = (form: Form): boolean => {
  let valid = true;
  // The fields must show their errors before one can take focus.
  flushSync(() => {
    valid = form.validate();
  });
  if (!valid) document.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
  return valid;
};
