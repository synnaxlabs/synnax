// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import type { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  declaresTab,
  type TabProps,
  useSelection,
} from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

/** @returns whether the Control tab has a field for any of the configs. */
export const hasControl = (configs: Map<string, Schematic.ElementConfig>): boolean =>
  declaresTab(configs, "control");

/** Whether several elements show their control icons. */
export const ControlTab = ({ configs, total }: TabProps): ReactElement => {
  const selection = useSelection(configs);
  const count = selection.values("control").length;
  return (
    <Form.Sections x>
      <Form.Section
        title="Control"
        actions={<MultiEdit.Reach count={count} total={total} />}
      >
        <Input.Item label="Control icon" align="start" padHelpText={false}>
          <Input.Switch
            value={selection.first("control")?.hidden !== true}
            onChange={(v) =>
              selection.update("control", (c) =>
                schematic.controlStateConfigZ.parse({ ...c, hidden: !v }),
              )
            }
          />
        </Input.Item>
      </Form.Section>
    </Form.Sections>
  );
};
