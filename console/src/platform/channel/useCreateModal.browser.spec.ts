// Copyright 2027 Synnax Labs, Inc.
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
  type project,
  type Synnax,
} from "@synnaxlabs/client";
import { createTestClient, holdRequests } from "@synnaxlabs/client/testutil";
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
import { createActiveState } from "@/platform/project/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  createTestClientWithGrants,
  getInputItem,
  pickOption,
  resizePage,
} from "@/testutil";

const client = createTestClient();

interface OpenModalOptions {
  /** The client of the modal. Defaults to the client of the specs. */
  client?: Synnax;
  analytics?: Analytics.Sink;
  params?: Channel.CreateParams;
  /** The project that is open. Defaults to none. */
  open?: project.Project;
  /** Receives the status notifications on each change. */
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
}

const openModal = async ({
  client: modalClient = client,
  analytics,
  params,
  open,
  onStatuses,
}: OpenModalOptions = {}): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(
    Channel.useCreateModal,
    params == null ? [] : [params],
    {
      client: modalClient,
      analytics,
      preloadedState: open == null ? undefined : { project: createActiveState(open) },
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
    it("should create a stored data channel at the top and close the modal", async () => {
      await openModal();
      const name = uniqueName("stored");
      setName(name);
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.virtual).toBe(false);
        expect(created.dataType.equals(DataType.FLOAT32)).toBe(true);
        expect(created.group).toBeUndefined();
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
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

    it("should copy a saved virtual video channel when create more is enabled", async () => {
      await openModal();
      fireEvent.click(getSwitch("Create more"));
      setName(uniqueName("virt"));
      selectKind("Virtual");
      fireEvent.click(screen.getByRole("button", { name: "Data type float32" }));
      fireEvent.click(await screen.findByRole("option", { name: "Video" }));
      await clickCreate();
      await emptyName();
      expect(getKind("Virtual").getAttribute("aria-pressed")).toBe("true");
      const second = uniqueName("virt");
      setName(second);
      await clickCreate();
      await waitFor(async () => {
        const created = await client.channels.retrieve(second);
        expect(created.virtual).toBe(true);
        expect(created.dataType.equals(DataType.VIDEO)).toBe(true);
      });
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

  describe("projects", () => {
    const createOpen = async (): Promise<project.Project> =>
      await client.projects.create({ name: uniqueName("open") });

    const retrieve = async (name: string) =>
      await client.channels.retrieve({ where: { name: { eq: name } } });

    it("should create each channel at the top of the open project when create more is enabled", async () => {
      const open = await createOpen();
      await openModal({ open });
      fireEvent.click(getSwitch("Create more"));
      for (const name of [uniqueName("first"), uniqueName("second")]) {
        setName(name);
        selectKind("Virtual");
        await clickCreate();
        await waitFor(async () => {
          const [ch] = await retrieve(name);
          expect(ch.project).toBe(open.key);
          expect(ch.group).toBeUndefined();
        });
        await waitFor(() =>
          expect(screen.getByPlaceholderText("Channel name")).toHaveValue(""),
        );
      }
    });

    it("should create a Global channel in a Global folder while a project is open", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      await openModal({ open: await createOpen(), params: { group: folder.key } });
      const name = uniqueName("global");
      setName(name);
      selectKind("Virtual");
      await clickCreate();
      await waitFor(async () => {
        const [ch] = await retrieve(name);
        expect(ch.group).toBe(folder.key);
        expect(ch.project).toBeUndefined();
      });
    });

    it("should create the next channel in the project that is open at that time", async () => {
      const { store } = await openModal({ open: await createOpen() });
      fireEvent.click(getSwitch("Create more"));
      setName(uniqueName("first"));
      const next = await createOpen();
      act(() => {
        store.dispatch(Session.Project.select(next.key));
      });
      await clickCreate();
      await waitFor(() =>
        expect(screen.getByPlaceholderText("Channel name")).toHaveValue(""),
      );
      const name = uniqueName("second");
      setName(name);
      await clickCreate();
      await waitFor(async () => {
        const [ch] = await retrieve(name);
        expect(ch.project).toBe(next.key);
      });
    });

    it("should create the next channel in the open project when the user clears a Global folder", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      const open = await createOpen();
      await openModal({ open, params: { group: folder.key } });
      fireEvent.click(getSwitch("Create more"));
      setName(uniqueName("global"));
      await clickCreate();
      await waitFor(() =>
        expect(screen.getByPlaceholderText("Channel name")).toHaveValue(""),
      );
      fireEvent.click(
        await screen.findByRole("button", { name: `Folder ${folder.name}` }),
      );
      fireEvent.click(await screen.findByRole("option", { name: "No folder" }));
      const name = uniqueName("top");
      setName(name);
      await clickCreate();
      await waitFor(async () => {
        const [ch] = await retrieve(name);
        expect(ch.project).toBe(open.key);
        expect(ch.group).toBeUndefined();
      });
    });

    it("should create a folder of the select in the open project", async () => {
      const open = await createOpen();
      await openModal({ open });
      const folder = uniqueName("folder");
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      fireEvent.change(await screen.findByPlaceholderText("Search folders..."), {
        target: { value: folder },
      });
      fireEvent.click(await screen.findByText(`Create folder "${folder}"`));
      await screen.findByRole("button", { name: `Folder ${folder}` });
      const name = uniqueName("nested");
      setName(name);
      selectKind("Virtual");
      await clickCreate();
      await waitFor(async () => {
        const [ch] = await retrieve(name);
        expect(ch.project).toBe(open.key);
        expect(ch.group).toBeDefined();
      });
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

    it.each([
      {
        holder: "channel",
        hold: async (name: string, folder: group.Group) =>
          await client.channels.create({
            name,
            dataType: DataType.FLOAT32,
            virtual: true,
            group: folder.key,
          }),
      },
      {
        holder: "group",
        hold: async (name: string, folder: group.Group) =>
          await client.groups.create({ name, parent: group.resourceID(folder.key) }),
      },
    ])(
      "should refuse a name that a $holder in the folder holds and create nothing",
      async ({ holder, hold }) => {
        const folder = await createFolder();
        const name = uniqueName("taken");
        await hold(name, folder);
        const named = async () =>
          await client.channels.retrieve({ where: { name: { eq: name } } });
        const before = (await named()).map(({ key }) => key);
        let statuses: Status.NotificationSpec[] = [];
        await openModal({
          params: { group: folder.key },
          onStatuses: (next) => (statuses = next),
        });
        createVirtual(name);
        await clickCreate();
        await screen.findByText(
          `A ${holder} named ${name} already exists in the same group`,
        );
        expect(statuses.filter(({ variant }) => variant === "error")).toEqual([]);
        expect(document.activeElement).toBe(
          screen.getByPlaceholderText("Channel name"),
        );
        expect((await named()).map(({ key }) => key)).toEqual(before);
      },
    );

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

    it("should open Create folder and create the channel in the folder it names", async () => {
      await openModal();
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      fireEvent.click(await screen.findByText("Create folder"));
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

    it("should withhold Create folder from a subject who cannot create folders", async () => {
      const as = await createTestClientWithGrants(client, {
        retrieve: [group.TYPE_RESOURCE_ID, channel.TYPE_RESOURCE_ID],
        create: [channel.TYPE_RESOURCE_ID],
      });
      await openModal({ client: as });
      fireEvent.click(screen.getByRole("button", { name: /^Folder / }));
      await screen.findByPlaceholderText("Search folders...");
      expect(screen.queryByText("Create folder")).toBeNull();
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

    it("should list Create folder above No folder under the divider", async () => {
      await openModal();
      const options = within(await openFolders()).getAllByRole("option");
      expect(options.slice(-2).map((o) => o.textContent)).toEqual([
        "Create folder",
        "No folder",
      ]);
    });

    it("should show No folder during a search", async () => {
      await openModal();
      const dialog = await openFolders();
      fireEvent.change(within(dialog).getByPlaceholderText("Search folders..."), {
        target: { value: uniqueName("absent") },
      });
      expect(await within(dialog).findByText(/^Create folder "/)).toBeTruthy();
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
  });

  describe("a save that is under way", () => {
    it("should keep its kind, so the other kinds cannot start a second save", async () => {
      const as = createTestClient();
      await openModal({ client: as });
      const name = uniqueName("slow");
      setName(name);
      const { release, sent } = holdRequests(as, "/channel/create");
      await clickCreate();
      await waitFor(() => expect(sent()).toBe(1));
      selectKind("Calculated");
      selectKind("Virtual");
      expect(getKind("Data").getAttribute("aria-pressed")).toBe("true");
      await act(async () => release());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const [created, ...others] = await client.channels.retrieve([name]);
      expect(created.virtual).toBe(false);
      expect(others).toEqual([]);
    });
  });

  describe("a failed save", () => {
    it("should say why in the footer, and keep the color of the button", async () => {
      const as = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      });
      await openModal({ client: as });
      setName(uniqueName("denied"));
      await clickCreate();
      expect(await screen.findByText(/^Failed to create channel/)).toBeTruthy();
      expect(findButton("Create").className).not.toContain("lyra--status-error");
    });
  });

  describe("description", () => {
    const gapBetween = (above: HTMLElement, below: HTMLElement): number =>
      below.getBoundingClientRect().top - above.getBoundingClientRect().bottom;

    it("should sit right under the name, and under an error of the name", async () => {
      await openModal();
      const name = screen.getByPlaceholderText("Channel name");
      const description = screen.getByRole("textbox", { name: "Description" });
      const gap = gapBetween(name, description);
      expect(gap).toBeGreaterThanOrEqual(0);
      expect(gap * 2).toBeLessThan(gapBetween(description, getInputItem("Kind")));
      await clickCreate();
      const error = await screen.findByText("Name is required");
      expect(gapBetween(name, error)).toBeGreaterThanOrEqual(0);
      expect(gapBetween(error, description)).toBeGreaterThanOrEqual(0);
    });

    it("should show its error at the edge of its text and move no field", async () => {
      await openModal();
      const name = screen.getByPlaceholderText("Channel name");
      const description = screen.getByRole("textbox", { name: "Description" });
      const gap = gapBetween(description, getKind("Data"));
      setDescription("a".repeat(1025));
      await clickCreate();
      const error = await screen.findByText(
        "Description must be at most 1024 characters long",
      );
      // The dialog can still be opening at the first measurement, at 98% of its size.
      expect(gapBetween(description, getKind("Data"))).toBeCloseTo(gap, -1);
      await waitFor(() =>
        expect(error.getBoundingClientRect().left).toBeCloseTo(
          name.getBoundingClientRect().left,
          0,
        ),
      );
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
