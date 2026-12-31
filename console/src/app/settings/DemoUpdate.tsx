// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useConfirmUpdate } from "@/feature/core/useConfirmUpdate";

interface DemoUpdateProps {
  name: string;
  from: string;
  to: string;
}

// Made-up: the dialog is the real one, and it starts no update.
export const DemoUpdate = ({ name, from, to }: DemoUpdateProps): ReactElement => {
  const client = Synnax.use();
  const confirm = useConfirmUpdate();
  const add = Status.useAdder();
  const handleClick = async (): Promise<void> => {
    if (client == null) return;
    const when = await confirm({
      activities: [],
      diskFull: false,
      scope: { client, name },
      from,
      to,
      waiting: false,
    });
    if (when != null)
      add({ variant: "info", message: `This demo does not update ${name}` });
  };
  return (
    <Button.Button variant="filled" onClick={() => void handleClick()}>
      Update
    </Button.Button>
  );
};
