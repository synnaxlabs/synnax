// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { CoreLink } from "@/platform/core-link";
import { Modals } from "@/platform/modals";
import { findOption } from "@/platform/picker/testutil";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  findDialogTriggerByText,
} from "@/testutil";

const client = createTestClient();

const schema = z.object({ link: z.string() });

const path = deep.path<z.infer<typeof schema>>();

interface FixtureProps {
  value: link.Key;
  onChange: (key: link.Key) => void;
}

const Fixture = ({ value, onChange }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { link: value },
    onChange: ({ values }) => onChange(values.link),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <CoreLink.Select path={path.link} />
    </Form.Form>
  );
};
Fixture.displayName = "Fixture";

const renderSelect = async (value: link.Key, as: Synnax = client) => {
  const onChange = vi.fn<(key: link.Key) => void>();
  const { wrapper } = await createConsoleWrapper({ client: as });
  render(
    <>
      <Fixture value={value} onChange={onChange} />
      <Modals.Stack />
    </>,
    { wrapper },
  );
  return onChange;
};

describe("CoreLink.Select", () => {
  let secret: string;
  const created: link.Key[] = [];

  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    ({ key: secret } = await client.secrets.create({
      name: uniqueName("Central API key"),
      source: "stored",
      value: "key",
    }));
  });

  afterEach(async () => {
    cleanup();
    for (const key of created.splice(0)) await client.links.delete(key);
  });

  const createLink = async (host: string): Promise<link.Link> => {
    const made = await client.links.create({
      name: uniqueName("Central"),
      route: { type: "dial", address: { host, port: 9191 } },
      secret,
    });
    created.push(made.key);
    return made;
  };

  it("should show each linked Core with its address and select it", async () => {
    const first = await createLink("first.example.com");
    const second = await createLink("second.example.com");
    const onChange = await renderSelect(first.key);
    fireEvent.click(await findDialogTriggerByText(first.name));
    const option = await findOption("Core", second.name);
    expect(option.textContent).toContain("second.example.com:9191");
    fireEvent.click(option);
    await waitFor(() => expect(onChange).toHaveBeenCalledWith(second.key));
  });

  it("should open the dialog that connects a Core", async () => {
    const { key, name } = await createLink("first.example.com");
    await renderSelect(key);
    fireEvent.click(await findDialogTriggerByText(name));
    fireEvent.click(await screen.findByText("Connect a Core"));
    expect(await screen.findByPlaceholderText("Core name")).toBeTruthy();
  });

  it("should not offer to connect a Core to a person who may not", async () => {
    const { key, name } = await createLink("first.example.com");
    const as = await createTestClientWithGrants(client, {
      retrieve: [link.TYPE_RESOURCE_ID],
    });
    await renderSelect(key, as);
    fireEvent.click(await findDialogTriggerByText(name));
    await findOption("Core", name);
    expect(screen.queryByText("Connect a Core")).toBeNull();
  });
});
