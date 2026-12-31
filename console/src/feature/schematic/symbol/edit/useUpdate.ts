// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import type { deep } from "@synnaxlabs/x";

/**
 * @returns a function that sets some fields of the object at path. It reads the object
 * as it is then, since a number field can commit late, and does nothing once the object
 * is gone.
 */
export const useUpdate = <T extends object>(
  path: deep.Target<T>,
): ((next: Partial<T>) => void) => {
  const { get, set } = Form.useContext();
  return (next) => {
    const current = get(path, { optional: true })?.value;
    if (current != null) set(path, { ...current, ...next });
  };
};
