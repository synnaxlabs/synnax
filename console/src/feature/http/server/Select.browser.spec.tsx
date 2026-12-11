// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
import { createHTTPServer } from "@/feature/http/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import {
  awaitGranted,
  createTestClientWithGrants,
  findDialogTrigger,
} from "@/testutil";

const path = deep.path<{ rack: number }>();

const client = createTestClient();

const RackProbe = (): ReactElement => {
  const value = Form.useFieldValue(path.rack, { optional: true });
  return <div>{`rack:${value ?? "none"}`}</div>;
};
RackProbe.displayName = "RackProbe";

const renderSelect = async (c: Synnax = client) =>
  await renderWithDeviceForm(
    <>
      <HTTP.Server.Select />
      <RackProbe />
      <Modals.Stack />
    </>,
    { deviceKey: "", client: c },
  );

// Other specs share the Core, so the first page of the list can leave the server out.
// The first page can also show the server, but the list empties while the search runs,
// so a click on that first option selects nothing.
const search = async (name: string): Promise<HTMLElement> => {
  fireEvent.click(await findDialogTrigger());
  const field = await screen.findByPlaceholderText("Search HTTP servers...");
  fireEvent.change(field, { target: { value: name } });
  return await waitFor(() => {
    const [option, ...rest] = within(screen.getByRole("listbox")).queryAllByRole(
      "option",
    );
    if (option?.textContent?.includes(name) !== true || rest.length > 0)
      throw new Error(`the search for ${name} has not answered`);
    return option;
  });
};

describe("HTTP.Server.Select", () => {
  it("should open the connect form from the footer", async () => {
    await renderSelect();
    fireEvent.click(await findDialogTrigger());
    fireEvent.click(await screen.findByText("Connect HTTP server"));
    expect(await screen.findByLabelText("Name")).toBeTruthy();
  });

  it("should offer the connect form to a user who may create only servers", async () => {
    const restricted = await createTestClientWithGrants(client, {
      retrieve: [http.server.TYPE_RESOURCE_ID],
      create: [http.server.TYPE_RESOURCE_ID],
    });
    await awaitGranted(restricted, http.server.TYPE_RESOURCE_ID);
    await renderSelect(restricted);
    fireEvent.click(await findDialogTrigger());
    expect(await screen.findByText("Connect HTTP server")).toBeTruthy();
  });

  it("should show the address of a server and set the rack of the task", async () => {
    const server = await createHTTPServer(client);
    await renderSelect();
    const option = await search(server.name);
    expect(option.textContent).toContain("api.example.com");
    fireEvent.click(option);
    await waitFor(() => expect(screen.getByText(`rack:${server.rack}`)).toBeTruthy());
    expect((await findDialogTrigger()).textContent).toContain(server.name);
  });
});
