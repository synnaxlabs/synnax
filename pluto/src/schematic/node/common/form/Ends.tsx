// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Ends } from "@/schematic/ends";

const path = deep.path<{ ends?: schematic.Ends }>();

/** Edits how pipes join the symbol or tank in the form. Absent takes the schematic's
 * ends. */
export const EndsField = (): ReactElement => {
  const value = Form.useFieldValue(path.ends, { optional: true });
  const { set } = Form.useContext();
  return (
    <Input.Item label="Pipe ends" align="start" padHelpText={false}>
      <Ends.Select
        value={value ?? undefined}
        inherits
        onChange={(v) => set(path.ends, v)}
      />
    </Input.Item>
  );
};
