// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createEntry } from "@/platform/icd/testutil";
import { expectRawChannel, saveRawReading } from "@/platform/scale/testutil";
import {
  awaitEditableForm,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

await preloadForms(UDP.Task.FORMS);

const client = createTestClient();

describe("UDP read task form", () => {
  it("should save the raw readings of a field beside its values", async () => {
    const { key: rack } = await client.racks.create({
      name: uniqueName("udp_rack"),
      integrations: ["udp"],
    });
    const socket = await client.udp.sockets.create({
      rack,
      name: uniqueName("udp_socket"),
      local: { port: 5032 },
    });
    const payload = icd.textPayloadZ.parse({
      format: "text",
      fields: [
        icd.delimitedTextFieldZ.parse({ name: "pressure", encoding: "delimited" }),
      ],
    });
    const draft = await client.tasks.create(
      {
        name: uniqueName("udp_read"),
        type: UDP.Task.READ_TYPE,
        config: UDP.Task.READ_SCHEMAS.config.parse({
          device: socket.key,
          entries: [await createEntry(client, payload)],
        }),
      },
      UDP.Task.READ_SCHEMAS,
    );
    const { container } = await renderTaskFormTab(UDP.Task.FORMS[UDP.Task.READ_TYPE], {
      client,
      taskKey: draft.key,
    });
    await awaitEditableForm();
    fireEvent.click(await screen.findByRole("treeitem", { name: /^pressure/ }));
    await saveRawReading();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      UDP.Task.READ_SCHEMAS,
    );
    await expectRawChannel(client, config.entries[0].messages[0].bindings[0]);
  });
});
