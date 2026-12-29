// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type link, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { COPY_SCHEMAS } from "@/feature/core-link/task/types";
import { Panel } from "@/platform/panel";

const { useResult } = Task.createRetrieve(COPY_SCHEMAS);

/** Props for {@link Holder}. */
export interface HolderProps {
  /** The key of the task that last copied to the other Core. */
  taskKey: task.Key;
  /** The link that it copied through. */
  through: link.Key;
  /** The name of the other Core. */
  there: string;
}

/**
 * Names the task that already copies to a Core, and opens it. A Core starts one copy to
 * each other Core, until that task is deleted or uses another link.
 */
export const Holder = ({
  taskKey,
  through,
  there,
}: HolderProps): ReactElement | null => {
  const { data } = useResult({ key: taskKey });
  const openTab = Panel.useOpenTab();
  if (data?.config.link !== through) return null;
  return (
    <Form.Section title="Another copy">
      <Status.Summary
        variant="warning"
        message={`${data.name} already copies to ${there}`}
        description="This task cannot start. Add the channels to that task, or delete it."
        center={false}
      />
      <Flex.Box x>
        <Button.Button
          variant="outlined"
          onClick={() =>
            openTab({ variant: "resource", resource: task.resourceID(taskKey) })
          }
        >
          <Icon.Task />
          {`Open ${data.name}`}
        </Button.Button>
      </Flex.Box>
    </Form.Section>
  );
};
