// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/range/explorer/sections/Sections.css";

import type { ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { State, variantOf } from "@/feature/range/explorer/sections/Heading";
import { CSS } from "@/platform/css";
import type { Origin } from "@/platform/origin";

const PATH = deep.path<{ where?: ranger.Where }>();

export interface CoreBarProps {
  cores: Origin.Core[];
}

/** One slim line of Cores. A click on a Core shows only its ranges. */
export const CoreBar = ({ cores }: CoreBarProps): ReactElement => {
  const { set } = Form.useContext();
  const where = Form.useFieldValue<ranger.Where | undefined>(PATH.where, {
    optional: true,
  });
  const labels = where?.labels ?? where?.and?.find((w) => w.labels != null)?.labels;
  return (
    <Flex.Box x wrap gap="small" align="center" className={CSS.B("range-cores")}>
      {cores.map((core) => {
        const only = labels?.length === 1 && labels[0] === core.key;
        return (
          <Button.Toggle
            key={core.key}
            size="small"
            variant="text"
            value={only}
            onChange={() =>
              set(PATH.where, only ? undefined : { and: [{ labels: [core.key] }] })
            }
          >
            <Status.Indicator variant={variantOf(core)} />
            {core.name}
            <State core={core} quiet />
          </Button.Toggle>
        );
      })}
    </Flex.Box>
  );
};
