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

import { Enumeration } from "@/enumeration";

export interface EnumerationFieldProps {
  /** Path to the enumeration that the node names. */
  path: deep.Path<enumeration.Key | undefined>;
  /** Path to the node's label, which names an enumeration that the node creates. */
  label: deep.Path<string>;
  /** Names an enumeration that the node creates when it has no label. */
  symbolName: string;
}

/** Picks the enumeration that a node draws. */
export const EnumerationField = ({
  path,
  label,
  symbolName,
}: EnumerationFieldProps): ReactElement => {
  const { set, remove, get } = Form.useContext();
  const key = Form.useFieldValue(path, { optional: true }) ?? undefined;
  return (
    <Input.Item label="Enumeration" padHelpText={false}>
      <Enumeration.Picker
        value={key}
        onChange={(next) => (next == null ? remove(path) : set(path, next))}
        draft={() => ({
          name: get<string>(label).value.trim() || symbolName,
          entries: Enumeration.createEntries(),
        })}
      />
    </Input.Item>
  );
};
