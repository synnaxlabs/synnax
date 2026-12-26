// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Picker } from "@/enumeration/Picker";
import { createEntries } from "@/enumeration/prompt";

export interface FieldProps {
  /** Path to the key of the enumeration. */
  path: deep.Path<enumeration.Key | undefined>;
  /** The name that a new enumeration starts with. */
  draftName: string;
}

/** Field is a form field that picks an enumeration, or creates one. */
export const Field = ({ path, draftName }: FieldProps): ReactElement => {
  const { set, remove } = Form.useContext();
  const key = Form.useFieldValue(path, { optional: true }) ?? undefined;
  return (
    <Input.Item label="Enumeration" padHelpText={false}>
      <Picker
        value={key}
        onChange={(next) => (next == null ? remove(path) : set(path, next))}
        draft={() => ({ name: draftName, entries: createEntries() })}
      />
    </Input.Item>
  );
};
