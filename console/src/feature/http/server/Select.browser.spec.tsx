// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Project } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
import { createHTTPServer } from "@/feature/http/testutil";
import { RackProbe, renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { Tree } from "@/platform/tree";
import {
  awaitGranted,
  awaitTextEditingElement,
  awaitTextEditingExit,
  commitTextEdit,
  createTestClientWithGrants,
  findDialogTrigger,
} from "@/testutil";

const client = createTestClient();

const renderSelect = async (c: Synnax = client) =>
  await renderWithDeviceForm(
    <Tree.Provider items={HTTP.TREE_ITEMS}>
      <HTTP.Server.Select />
      <RackProbe />
      <Modals.Stack />
    </Tree.Provider>,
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
  it("should offer the servers of the edited record's project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const { key: rack } = await client.racks.create({ name: uniqueName("http_rack") });
    const prefix = await createInEachScope(client, own.key, async (name, project) =>
      client.http.servers.create({
        rack,
        name,
        address: { host: "api.example.com" },
        project,
      }),
    );
    await renderWithDeviceForm(
      <Project.DocumentProvider value={own.key}>
        <HTTP.Server.Select />
      </Project.DocumentProvider>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    await expectScopedOptions(prefix, "Search HTTP servers...");
  });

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

  it("should rename a server in the open list", async () => {
    const server = await createHTTPServer(client);
    await renderSelect();
    const option = await search(server.name);
    fireEvent.contextMenu(option);
    fireEvent.click(await screen.findByText("Rename"));
    const field = await awaitTextEditingElement();
    expect(option.contains(field)).toBe(true);
    const name = uniqueName("renamed");
    commitTextEdit(field, name);
    await waitFor(async () =>
      expect((await client.http.servers.retrieve({ key: server.key })).name).toBe(name),
    );
    await awaitTextEditingExit();
  });

  it("should bracket an IPv6 host before the port", async () => {
    const server = await createHTTPServer(client, {
      address: { host: "fe80::1", port: 8080 },
    });
    await renderSelect();
    const option = await search(server.name);
    expect(option.textContent).toContain("[fe80::1]:8080");
  });
});
