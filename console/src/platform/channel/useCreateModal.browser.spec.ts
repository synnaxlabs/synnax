// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  group,
  NotFoundError,
  type Synnax,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Channel } from "@/platform/channel";
import {
  findButton,
  findLastButton,
  getSwitch,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import {
  CaptureStatuses,
  createTestClientWithGrants,
  pickOption,
  resizePage,
} from "@/testutil";

const client = createTestClient();

interface OpenModalOptions {
  /** The client of the modal. Defaults to the client of the specs. */
  client?: Synnax;
  analytics?: Analytics.Sink;
  params?: Channel.CreateParams;
  /** Receives the status notifications on each change. */
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
}

const openModal = async ({
  client: modalClient = client,
  analytics,
  params,
  onStatuses,
}: OpenModalOptions = {}): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(
    Channel.useCreateModal,
    params == null ? [] : [params],
    {
      client: modalClient,
      analytics,
      extra:
        onStatuses == null ? undefined : createElement(CaptureStatuses, { onStatuses }),
    },
  );
  await screen.findByPlaceholderText("Channel name");
  return handle;
};

const setName = (name: string): void => {
  fireEvent.change(screen.getByPlaceholderText("Channel name"), {
    target: { value: name },
  });
};

const setDescription = (description: string): void => {
  fireEvent.change(screen.getByRole("textbox", { name: "Description" }), {
    target: { value: description },
  });
};

const getKind = (name: string): HTMLElement => screen.getByRole("button", { name });

const selectKind = (name: string): void => {
  fireEvent.click(getKind(name));
};

const clickCreate = async (): Promise<void> => {
  await act(async () => {
    fireEvent.click(findButton("Create"));
  });
};

describe("useCreateModal", () => {
  describe("kind", () => {
    it("should start as a data channel", async () => {
      await openModal();
      expect(getKind("Data").getAttribute("aria-pressed")).toBe("true");
      expect(getKind("Virtual").getAttribute("aria-pressed")).toBe("false");
    });
  });

  describe("data type", () => {
    const openDataTypes = async (): Promise<void> => {
      fireEvent.click(screen.getByRole("button", { name: "Data type float32" }));
      await screen.findByText("Timestamp");
    };

    const pickDataType = async (name: string): Promise<void> => {
      await openDataTypes();
      fireEvent.click(await screen.findByText(name));
      await screen.findByRole("button", { name: `Data type ${name}` });
    };

    it.each([
      { kind: "Data", virtual: false },
      { kind: "Virtual", virtual: true },
    ])("should create a video channel of the kind $kind", async ({ kind, virtual }) => {
      await openModal();
      const name = uniqueName("video");
      setName(name);
      selectKind(kind);
      await pickDataType("Video");
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.virtual).toBe(virtual);
        expect(created.dataType.equals(DataType.VIDEO)).toBe(true);
      });
    });

    it("should keep the data type when the kind changes", async () => {
      await openModal();
      const name = uniqueName("kept");
      setName(name);
      selectKind("Virtual");
      await pickDataType("int16");
      selectKind("Data");
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.virtual).toBe(false);
        expect(created.dataType.equals(DataType.INT16)).toBe(true);
      });
    });
  });

  describe("creation", () => {
    it("should create a stored data channel and close the modal", async () => {
      await openModal();
      const name = uniqueName("noidx");
      setName(name);
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.virtual).toBe(false);
        expect(created.dataType.equals(DataType.FLOAT32)).toBe(true);
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
    });

    it("should create a virtual channel", async () => {
      await openModal();
      const name = uniqueName("virt");
      setName(name);
      selectKind("Virtual");
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.virtual).toBe(true);
      });
    });

    it("should store the description without its outer white space", async () => {
      await openModal();
      const name = uniqueName("virt");
      setName(name);
      selectKind("Virtual");
      setDescription("  Pressure at the inlet\n");
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.description).toBe("Pressure at the inlet");
      });
    });

    it("should wrap a long description and keep the width of the dialog", async () => {
      await resizePage(1440, 900);
      await openModal();
      const input = screen.getByRole("textbox", { name: "Description" });
      const width = input.getBoundingClientRect().width;
      setDescription("a".repeat(1000));
      await waitFor(() => expect(input).toHaveValue("a".repeat(1000)));
      expect(input.getBoundingClientRect().width).toBe(width);
      expect(input.scrollWidth).toBe(input.clientWidth);
    });

    it("should report the channel it created", async () => {
      const analytics = createTestSink();
      await openModal({ analytics });
      setName(uniqueName("virt"));
      selectKind("Virtual");
      await clickCreate();
      await waitFor(() =>
        expect(analytics.capture).toHaveBeenCalledWith("channel_created", {
          calculated: false,
        }),
      );
    });

    const emptyName = async (): Promise<void> =>
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(""),
      );

    it("should copy each field but the name of a saved data channel when create more is enabled", async () => {
      await openModal();
      fireEvent.click(getSwitch("Create more"));
      const first = uniqueName("data");
      setName(first);
      fireEvent.click(screen.getByText("float32"));
      fireEvent.click(await screen.findByRole("option", { name: "int64" }));
      setDescription("Pressure at the inlet");
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(first);
        expect(created.dataType.equals(DataType.INT64)).toBe(true);
      });
      await emptyName();
      expect(getKind("Data").getAttribute("aria-pressed")).toBe("true");
      const second = uniqueName("data");
      setName(second);
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(second);
        expect(created.dataType.equals(DataType.INT64)).toBe(true);
        expect(created.description).toBe("Pressure at the inlet");
      });
    });

    it("should copy the kind of a saved virtual channel when create more is enabled", async () => {
      await openModal();
      fireEvent.click(getSwitch("Create more"));
      setName(uniqueName("virt"));
      selectKind("Virtual");
      await clickCreate();
      await emptyName();
      expect(getKind("Virtual").getAttribute("aria-pressed")).toBe("true");
      const second = uniqueName("virt");
      setName(second);
      await clickCreate();
      await waitFor(async () =>
        expect((await client.channels.retrieve(second)).virtual).toBe(true),
      );
    });
  });

  describe("keys", () => {
    it("should pick a kind once with Enter on its focused button", async () => {
      await openModal();
      const virtual = getKind("Virtual");
      virtual.focus();
      await userEvent.keyboard("{Enter}");
      await waitFor(() => expect(virtual.getAttribute("aria-pressed")).toBe("true"));
      expect(getKind("Data").getAttribute("aria-pressed")).toBe("false");
    });

    it("should keep the kind when Enter lands on the kind that is already picked", async () => {
      await openModal();
      const data = getKind("Data");
      data.focus();
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await waitFor(() => expect(data.getAttribute("aria-pressed")).toBe("true"));
      expect(getKind("Virtual").getAttribute("aria-pressed")).toBe("false");
    });
  });

  describe("folders", () => {
    const createFolder = async (): Promise<group.Group> =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    const createVirtual = (name: string): void => {
      setName(name);
      selectKind("Virtual");
    };

    /** @returns the folder of the channel of the name, wherever the channel is. */
    const folderOf = async (name: string): Promise<group.Key | undefined> => {
      const [ch] = await client.channels.retrieve({ where: { name: { eq: name } } });
      return ch.group;
    };

    it("should create the channel in the folder that opens the modal", async () => {
      const folder = await createFolder();
      await openModal({ params: { group: folder.key } });
      expect(await screen.findByText(folder.name)).toBeTruthy();
      const name = uniqueName("virt");
      createVirtual(name);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(name)).toEqual(folder.key));
    });

    it("should create the channel in the folder picked in the modal", async () => {
      const folder = await createFolder();
      await openModal();
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      await pickOption(folder.name, "Search folders...");
      const name = uniqueName("virt");
      createVirtual(name);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(name)).toEqual(folder.key));
    });

    it("should create a channel at the top when no folder is picked", async () => {
      await openModal();
      const name = uniqueName("virt");
      createVirtual(name);
      await clickCreate();
      await waitFor(async () =>
        expect((await client.channels.retrieve(name)).group).toBeUndefined(),
      );
    });

    it("should keep the folder for the next channel when create more is enabled", async () => {
      const folder = await createFolder();
      await openModal({ params: { group: folder.key } });
      fireEvent.click(getSwitch("Create more"));
      const first = uniqueName("virt");
      createVirtual(first);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(first)).toEqual(folder.key));
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(""),
      );
      const second = uniqueName("virt");
      createVirtual(second);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(second)).toEqual(folder.key));
    });

    it("should refuse a name that a channel in the folder holds and create nothing", async () => {
      const folder = await createFolder();
      const taken = await client.channels.create({
        name: uniqueName("taken"),
        dataType: DataType.FLOAT32,
        virtual: true,
        group: folder.key,
      });
      let statuses: Status.NotificationSpec[] = [];
      await openModal({
        params: { group: folder.key },
        onStatuses: (next) => (statuses = next),
      });
      createVirtual(taken.name);
      await clickCreate();
      await screen.findByText(
        `A channel named ${taken.name} already exists in the same group`,
      );
      expect(statuses.filter(({ variant }) => variant === "error")).toEqual([]);
      expect(document.activeElement).toBe(screen.getByPlaceholderText("Channel name"));
      const named = await client.channels.retrieve({
        where: { name: { eq: taken.name } },
      });
      expect(named.map(({ key }) => key)).toEqual([taken.key]);
    });

    const findFolder = async (name: string): Promise<group.Group> =>
      await waitFor(async () => {
        const [found] = await client.groups.retrieve({ where: { name: { eq: name } } });
        expect(found).toBeDefined();
        return found;
      });

    it("should create a folder at the top from the search text and create the channel in it", async () => {
      await openModal();
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      const name = uniqueName("folder");
      fireEvent.change(await screen.findByPlaceholderText("Search folders..."), {
        target: { value: name },
      });
      fireEvent.click(await screen.findByText(`Create folder "${name}"`));
      expect(
        await screen.findByRole("button", { name: `Folder ${name}` }),
      ).toBeTruthy();
      const folder = await findFolder(name);
      expect(folder.scope).toBe("channel");
      expect(folder.parent).toBeUndefined();
      const ch = uniqueName("virt");
      createVirtual(ch);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(ch)).toEqual(folder.key));
    });

    it("should open New folder and create the channel in the folder it names", async () => {
      await openModal();
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      fireEvent.click(await screen.findByText("New folder"));
      const name = uniqueName("folder");
      fireEvent.change(await screen.findByPlaceholderText("Name"), {
        target: { value: name },
      });
      await act(async () => {
        fireEvent.click(findLastButton("Create"));
      });
      expect(await screen.findByText(name)).toBeTruthy();
      const folder = await findFolder(name);
      expect(folder.parent).toBeUndefined();
      const ch = uniqueName("virt");
      createVirtual(ch);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(ch)).toEqual(folder.key));
    });

    it("should withhold New folder from a subject who cannot create folders", async () => {
      const as = await createTestClientWithGrants(client, {
        retrieve: [group.TYPE_RESOURCE_ID, channel.TYPE_RESOURCE_ID],
        create: [channel.TYPE_RESOURCE_ID],
      });
      await openModal({ client: as });
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      await screen.findByPlaceholderText("Search folders...");
      expect(screen.queryByText("New folder")).toBeNull();
    });

    const openFolders = async (): Promise<HTMLElement> => {
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      const search = await screen.findByPlaceholderText("Search folders...");
      const dialog = search.closest<HTMLElement>('[role="dialog"]');
      if (dialog == null) throw new Error("no dialog holds the folder search");
      return dialog;
    };

    it("should mark No folder and show it in the trigger for a channel at the top", async () => {
      await openModal();
      expect(
        await screen.findByRole("button", { name: "Folder No folder" }),
      ).toBeTruthy();
      const none = within(await openFolders()).getByRole("option", {
        name: "No folder",
      });
      expect(none.getAttribute("aria-selected")).toBe("true");
    });

    it("should list New folder above No folder under the divider", async () => {
      await openModal();
      const options = within(await openFolders()).getAllByRole("option");
      expect(options.slice(-2).map((o) => o.textContent)).toEqual([
        "New folder",
        "No folder",
      ]);
    });

    it("should show No folder during a search", async () => {
      await openModal();
      const dialog = await openFolders();
      fireEvent.change(within(dialog).getByPlaceholderText("Search folders..."), {
        target: { value: uniqueName("absent") },
      });
      expect(await within(dialog).findByText(/^Create folder/)).toBeTruthy();
      expect(within(dialog).getByText("No folder")).toBeTruthy();
    });

    it("should create the channel at the top after No folder clears the folder", async () => {
      const folder = await createFolder();
      await openModal({ params: { group: folder.key } });
      await screen.findByRole("button", { name: `Folder ${folder.name}` });
      fireEvent.click(within(await openFolders()).getByText("No folder"));
      expect(
        await screen.findByRole("button", { name: "Folder No folder" }),
      ).toBeTruthy();
      const name = uniqueName("virt");
      createVirtual(name);
      await clickCreate();
      await waitFor(async () =>
        expect((await client.channels.retrieve(name)).group).toBeUndefined(),
      );
    });

    it("should refuse a name that a folder beside the channel holds", async () => {
      const folder = await createFolder();
      const sibling = await client.groups.create({
        name: uniqueName("sibling"),
        parent: group.resourceID(folder.key),
      });
      let statuses: Status.NotificationSpec[] = [];
      await openModal({
        params: { group: folder.key },
        onStatuses: (next) => (statuses = next),
      });
      createVirtual(sibling.name);
      await clickCreate();
      await screen.findByText(
        `A group named ${sibling.name} already exists in the same group`,
      );
      expect(statuses.filter(({ variant }) => variant === "error")).toEqual([]);
    });
  });

  describe("validation", () => {
    it("should keep the modal open and show an error when the name is empty", async () => {
      await openModal();
      await clickCreate();
      await waitFor(() => expect(screen.getByText("Name is required")).toBeTruthy());
      expect(screen.getByPlaceholderText("Channel name")).toBeTruthy();
    });

    it("should refuse a description past the cap at its field and create nothing", async () => {
      await openModal();
      const name = uniqueName("long");
      setName(name);
      selectKind("Virtual");
      setDescription("a".repeat(1025));
      await clickCreate();
      await waitFor(() =>
        expect(
          screen.getByText("Description must be at most 1024 characters long"),
        ).toBeTruthy(),
      );
      const err = await client.channels.retrieve(name).then(
        () => null,
        (e: unknown) => e,
      );
      expect(NotFoundError.matches(err)).toBe(true);
    });
  });
});
