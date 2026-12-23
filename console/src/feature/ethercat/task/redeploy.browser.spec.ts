// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  expectRedeployTooltip,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";

const client = createTestClient();

await preloadForms(EtherCAT.Task.FORMS);

describe("Redeploy", () => {
  it.each(Object.entries(EtherCAT.Task.FORMS))(
    "should name the device in the tooltip of an %s task",
    async (type, Form) => {
      const draft = await client.tasks.create({
        name: uniqueName("redeploy"),
        type,
        config: {},
      });
      await renderTaskFormTab(Form, { client, taskKey: draft.key });
      await reportTaskRunning(client, draft, "stale");
      await expectRedeployTooltip(
        "This task or its device changed since deploy. Redeploy to apply.",
      );
    },
  );
});
