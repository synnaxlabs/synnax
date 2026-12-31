// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  ethercat,
  rack,
  type resource,
  status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { caseconv, id, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  CONTROL_ENTRY,
  createBusSlave,
  createDewesoftXSettings,
  createIdentifier,
  createMaster,
  createReachedStatus,
  createSettingsDescription,
  createWarningStatus,
  STATUS_ENTRY,
  STRAIN_ENTRY,
  STRAIN_SAMPLE_ENTRY,
} from "@/feature/ethercat/testutil";
import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import {
  answerCommandsUntil,
  answerNextCommand,
  type CommandAnswer,
  reportTaskRunning,
  reportTaskStopped,
} from "@/platform/task/testutil";
import {
  CaptureStatuses,
  createTestClientWithGrants,
  fakePickedFile,
  getBySelector,
  interceptFilePicker,
  setViewport,
} from "@/testutil";

const client = createTestClient();

const onCreateReadTask = vi.fn();
const onCreateWriteTask = vi.fn();
const onBack = vi.fn();

const useConfigureWithActionsModal = Modals.create<Device.ConfigureModalParams>(
  ({ deviceKey, close }) => (
    <EtherCAT.Device.HARDWARE.Configure
      deviceKey={deviceKey}
      close={close}
      onCreateReadTask={onCreateReadTask}
      onCreateWriteTask={onCreateWriteTask}
      onBack={onBack}
    />
  ),
);

const useConnectStepModal = Modals.create(() => <Device.ConnectFrame />);

const IDENTIFIER_FORMAT_ERROR =
  "Identifier must start with a letter and contain only letters, numbers, and underscores";

const OP_MODE = { index: 0, assignActivate: 0x0300 };

const FILTER: ethercat.StartupParameter = {
  index: 0x8000,
  subIndex: 0x15,
  dataType: "uint16",
  value: 3,
  name: "Filter",
};

interface SetupArgs {
  configured?: boolean;
  useOpen?: typeof Device.useConfigureModal;
  analytics?: Analytics.Sink;
  startupParameters?: ethercat.StartupParameter[];
  settings?: ethercat.slave.New["settings"];
  inputs?: ethercat.slave.InputEntry[];
  outputs?: ethercat.slave.OutputEntry[];
  vendorId?: number;
  productCode?: number;
  revision?: number;
  switchedAt?: number;
  networkName?: string;
  position?: number;
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
  /** The client that opens the dialog. */
  as?: Synnax;
}

const VENDOR_ID = 0xdebe50f7;

/** Puts slaves with no identifier ahead of the slave on the bus, so it is at slot. */
const moveToSlot = async (
  master: ethercat.master.Master,
  slave: ethercat.slave.Slave,
  slot: number,
) => {
  const ahead = await Promise.all(
    Array.from(
      { length: slot - 1 },
      async () =>
        await client.ethercat.slaves.create({
          rack: master.rack,
          master: master.key,
          name: uniqueName("ahead"),
          vendorId: 2,
          productCode: 1,
          revision: 1,
        }),
    ),
  );
  await client.ethercat.masters.dispatch(
    master.key,
    ethercat.master.set({
      path: ["slaves"],
      value: [...ahead.map((a) => a.key), slave.key],
    }),
  );
};

const setup = async ({
  configured = true,
  useOpen = Device.useConfigureModal,
  analytics,
  startupParameters = [],
  settings,
  inputs = [],
  outputs = [],
  vendorId = VENDOR_ID,
  productCode = 0,
  revision = 0,
  switchedAt,
  networkName,
  position,
  onStatuses,
  as = client,
}: SetupArgs = {}) => {
  const rack = await client.racks.create({ name: uniqueName("ecat_rack") });
  const master = await createMaster(client, rack.key);
  if (networkName != null)
    await client.ethercat.masters.dispatch(
      master.key,
      ethercat.master.set({ path: ["network_name"], value: networkName }),
    );
  const slave = await createBusSlave(client, master, {
    name: uniqueName("slave"),
    identifier: configured ? createIdentifier() : "",
    opModes: [
      {
        name: "DC",
        assignActivate: 0x0300,
        sync0Factor: 1,
        sync0Shift: 0,
        sync1Factor: 0,
        sync1Shift: 0,
      },
    ],
    opMode: OP_MODE,
    startupParameters: ethercat.slave.startupParameterZ
      .array()
      .parse(startupParameters),
    settings,
    pdos: { inputs, outputs },
    vendorId,
    productCode,
    revision,
    switchedAt,
  });
  if (position != null) await moveToSlot(master, slave, position);
  await createReachedStatus(client, slave);
  await renderModalOpener(
    useOpen,
    [{ deviceKey: slave.key, hardware: EtherCAT.Device.HARDWARE }],
    {
      client: as,
      analytics,
      extra:
        onStatuses == null ? undefined : <CaptureStatuses onStatuses={onStatuses} />,
    },
  );
  await waitFor(() => expect(nameInput().value).toEqual(slave.name));
  return slave;
};

const nameInput = (): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox", { name: "Name" });
const identifierInput = (): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox", { name: /^Identifier/ });

const cell = (name: string): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox", { name });

const commit = (name: string, value: string) => {
  const input = cell(name);
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

const paste = (name: string, text: string) => {
  const input = cell(name);
  fireEvent.focus(input);
  const clipboardData = new DataTransfer();
  clipboardData.setData("text/plain", text);
  // fireEvent.paste copies only own properties onto a new DataTransfer, which drops
  // the data set above.
  fireEvent(input, new ClipboardEvent("paste", { clipboardData, bubbles: true }));
};

const save = async (label = "Save") => {
  await act(async () => {
    fireEvent.click(findButton(label));
  });
};

const retrieve = async (key: ethercat.slave.Key): Promise<ethercat.slave.Slave> =>
  await client.ethercat.slaves.retrieve({ key });

describe("EtherCAT.Device.HARDWARE.Configure", () => {
  beforeEach(() => {
    onCreateReadTask.mockClear();
    onCreateWriteTask.mockClear();
    onBack.mockClear();
  });

  it("should save the name and identifier and keep the sync mode", async () => {
    const identifier = createIdentifier();
    const slave = await setup();
    const name = uniqueName("renamed");
    fireEvent.change(nameInput(), { target: { value: name } });
    fireEvent.change(identifierInput(), { target: { value: identifier } });
    await save();
    await waitFor(async () => {
      const updated = await retrieve(slave.key);
      expect(updated.name).toEqual(name);
      expect(updated.identifier).toEqual(identifier);
      expect(updated.opMode).toEqual(OP_MODE);
    });
    await waitFor(() => expect(screen.queryByText("General")).toBeNull());
  });

  it("should keep the time of the last switch to Synnax", async () => {
    const identifier = createIdentifier();
    const switchedAt = 1_763_070_000_000_000_000;
    const slave = await setup({ switchedAt });
    fireEvent.change(identifierInput(), { target: { value: identifier } });
    await save();
    await waitFor(async () => {
      const updated = await retrieve(slave.key);
      expect(updated.identifier).toEqual(identifier);
      expect(updated.switchedAt).toEqual(new TimeStamp(switchedAt));
    });
  });

  it("should configure a new slave", async () => {
    const identifier = createIdentifier();
    const slave = await setup({ configured: false });
    expect(screen.getByRole("textbox", { name: "Identifier *" })).toHaveProperty(
      "placeholder",
      "",
    );
    fireEvent.change(identifierInput(), { target: { value: identifier } });
    await save();
    await waitFor(async () =>
      expect((await retrieve(slave.key)).identifier).not.toEqual(""),
    );
  });

  it("should not save an identifier that does not start with a letter", async () => {
    const slave = await setup();
    fireEvent.change(identifierInput(), { target: { value: "1x" } });
    await save();
    await screen.findByText(IDENTIFIER_FORMAT_ERROR);
    const unchanged = await retrieve(slave.key);
    expect(unchanged.identifier).toEqual(slave.identifier);
  });

  it("should not save an identifier that gives the channel names of an NI device", async () => {
    const identifier = createIdentifier();
    const rack = await client.racks.create({ name: uniqueName("ecat_rack") });
    const other = await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_device"),
      resourceName: id.create(),
      model: "USB-6000",
      identifier,
    });
    const slave = await setup();
    fireEvent.change(identifierInput(), { target: { value: identifier } });
    await save();
    await screen.findByText(
      `Device ${other.name} has an identifier that gives the same channel names. ` +
        "Pick another identifier.",
    );
    const unchanged = await retrieve(slave.key);
    expect(unchanged.identifier).toEqual(slave.identifier);
  });

  it("should ask for a name and not save without one", async () => {
    const slave = await setup();
    fireEvent.change(nameInput(), { target: { value: "" } });
    await screen.findByText("Name is required");
    await save();
    expect(screen.getByText("Name is required")).toBeTruthy();
    expect((await retrieve(slave.key)).name).toEqual(slave.name);
  });

  it("should flag the empty identifier of a new slave only after Save", async () => {
    await setup({ configured: false });
    fireEvent.change(nameInput(), { target: { value: uniqueName("renamed") } });
    expect(screen.queryByText(IDENTIFIER_FORMAT_ERROR)).toBeNull();
    await save();
    await screen.findByText(IDENTIFIER_FORMAT_ERROR);
  });

  it("should show the network name and slot of the slave", async () => {
    await setup({ networkName: "Ethernet 2", position: 3 });
    expect(screen.getByText("Ethernet 2, slot 3")).toBeTruthy();
  });

  it("should suggest identifiers from the slot and network of the slave", async () => {
    await setup({ networkName: "Ethernet 2", position: 3 });
    findButton("s3");
    findButton("slot3");
    fireEvent.click(findButton("e2_s3"));
    expect(identifierInput().value).toEqual("e2_s3");
  });

  it("should show the interface of a master that names no network", async () => {
    const slave = await setup({ position: 3 });
    const master = await client.ethercat.masters.retrieve({ key: slave.master });
    expect(await screen.findByText(`${master.interface}, slot 3`)).toBeTruthy();
    findButton("s3");
    findButton("slot3");
  });

  it("should suggest a shorter network identifier when the first does not fit", async () => {
    await setup({ networkName: "enp0s31f6", position: 12 });
    findButton("enp_s12");
    expect(screen.queryByRole("button", { name: "enp0s31f6_s12" })).toBeNull();
  });

  it("should report the make of a slave it configures for the first time", async () => {
    const identifier = createIdentifier();
    const analytics = createTestSink();
    await setup({ configured: false, analytics });
    fireEvent.change(identifierInput(), { target: { value: identifier } });
    await save();
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_configured", {
        make: EtherCAT.Device.MAKE,
      }),
    );
  });

  it("should not report a change to a configured slave", async () => {
    const analytics = createTestSink();
    const slave = await setup({ analytics });
    const name = uniqueName("renamed");
    fireEvent.change(nameInput(), { target: { value: name } });
    await save();
    await waitFor(async () => expect((await retrieve(slave.key)).name).toEqual(name));
    await waitFor(() => expect(screen.queryByText("General")).toBeNull());
    expect(analytics.capture).not.toHaveBeenCalledWith(
      "device_configured",
      expect.anything(),
    );
  });

  describe("startup parameters", () => {
    it("should show the address of a saved parameter in hexadecimal", async () => {
      await setup({ startupParameters: [FILTER] });
      expect(cell("Index 1").value).toEqual("0x8000");
      expect(cell("Subindex 1").value).toEqual("0x15");
      expect(cell("Name 1").value).toEqual("Filter");
    });

    it("should save a parameter added in the table", async () => {
      const slave = await setup();
      fireEvent.click(findButton("Add parameter"));
      commit("Index 1", "8000");
      commit("Subindex 1", "0x15");
      commit("Value 1", "3");
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([
          { index: 0x8000, subIndex: 0x15, dataType: "uint8", value: 3, name: "" },
        ]),
      );
    });

    it("should keep the last address when the text is not hexadecimal", async () => {
      await setup({ startupParameters: [FILTER] });
      commit("Index 1", "0x8g00");
      commit("Subindex 1", "0x100");
      expect(cell("Index 1").value).toEqual("0x8000");
      expect(cell("Subindex 1").value).toEqual("0x15");
    });

    it("should read a pasted address as hexadecimal", async () => {
      const slave = await setup();
      fireEvent.click(findButton("Add parameter"));
      paste("Index 1", "8000\t15\tuint16\t3\tFilter");
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([FILTER]),
      );
    });

    it("should read a TwinCAT data type name", async () => {
      const slave = await setup();
      fireEvent.click(findButton("Add parameter"));
      paste("Index 1", "8000\t15\tUINT\t3\tFilter");
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([FILTER]),
      );
    });

    it("should give a parameter that a paste adds the default data type", async () => {
      const slave = await setup();
      fireEvent.click(findButton("Add parameter"));
      paste("Index 1", "8000\t15\n8001\t16");
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([
          { index: 0x8000, subIndex: 0x15, dataType: "uint8", value: 0, name: "" },
          { index: 0x8001, subIndex: 0x16, dataType: "uint8", value: 0, name: "" },
        ]),
      );
    });

    it("should keep the data type when the pasted one is unknown", async () => {
      const slave = await setup();
      fireEvent.click(findButton("Add parameter"));
      paste("Index 1", "8000\t15\tSTRING\t3");
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([
          { index: 0x8000, subIndex: 0x15, dataType: "uint8", value: 3, name: "" },
        ]),
      );
    });

    it("should not save a value that the data type cannot hold", async () => {
      const slave = await setup({ startupParameters: [FILTER] });
      commit("Value 1", "70000");
      await save();
      await waitFor(() =>
        expect(cell("Value 1").getAttribute("aria-invalid")).toEqual("true"),
      );
      expect(screen.getByText("Startup parameters")).toBeTruthy();
      expect((await retrieve(slave.key)).startupParameters).toEqual([FILTER]);
    });

    describe("import from an ESI file", () => {
      const initCmd = (
        transition: string,
        index: string,
        subIndex: string,
        data: string,
        comment: string,
        attributes = "",
      ) => `<InitCmd${attributes}>
        <Transition>${transition}</Transition>
        <Index>${index}</Index>
        <SubIndex>${subIndex}</SubIndex>
        <Data>${data}</Data>
        <Comment>${comment}</Comment>
      </InitCmd>`;

      const VENDOR = "#xDEBE50F7";

      const ESI = `<?xml version="1.0" encoding="utf-8"?>
      <EtherCATInfo>
        <Vendor><Id>${VENDOR}</Id></Vendor>
        <Descriptions>
          <Devices>
            <Device>
              <Type ProductCode="252" RevisionNo="#x00010000">IOLITEr 6xSTG</Type>
              <Mailbox>
                <CoE>
                  ${initCmd("IP", "32800", "9", "0100", "Bus1 mode")}
                  ${initCmd("IP", "32800", "10", "0300", "Bus2 mode")}
                </CoE>
              </Mailbox>
            </Device>
            <Device>
              <Type ProductCode="#x66" RevisionNo="#x01000001">SIRIUSe 8xAI</Type>
              <Mailbox>
                <CoE>
                  ${initCmd("IP", "#x8020", "07", "0600", "OperationMode")}
                  ${initCmd("PS", "#x8040", "#x06", "0000a040", "Excitation")}
                  ${initCmd("SO", "#x8040", "1", "01", "Starts in OP")}
                  ${initCmd("PS", "#x1c12", "0", "000000", "Three bytes")}
                  ${initCmd("PS", "#x1c13", "0", "0100", "Complete", ' CompleteAccess="1"')}
                  ${initCmd("PS", "#x8050", "1", "FFFFFFFFFFFFFFFF", "Minus one")}
                </CoE>
              </Mailbox>
            </Device>
          </Devices>
        </Descriptions>
      </EtherCATInfo>`;

      /** @returns an ESI file of the vendor with one device of each mailbox. */
      const esiOf = (mailboxes: string[], vendor = VENDOR) =>
        `<EtherCATInfo><Vendor><Id>${vendor}</Id></Vendor><Descriptions><Devices>
          ${mailboxes
            .map(
              (mailbox, i) => `<Device>
                <Type ProductCode="${0x67 + i}" RevisionNo="1">SIRIUSe ${i + 1}</Type>
                <Mailbox>${mailbox}</Mailbox>
              </Device>`,
            )
            .join("")}
        </Devices></Descriptions></EtherCATInfo>`;

      const SIRIUS = { productCode: 0x66, revision: 0x01000001 };
      const OPERATION_MODE: ethercat.StartupParameter = {
        index: 0x8020,
        subIndex: 7,
        dataType: "uint16",
        value: 6,
        name: "OperationMode",
      };
      const EXCITATION: ethercat.StartupParameter = {
        index: 0x8040,
        subIndex: 6,
        dataType: "uint32",
        value: 0x40a00000,
        name: "Excitation",
      };

      const importFile = (name: string, contents: string | Uint8Array<ArrayBuffer>) => {
        const picker = interceptFilePicker();
        fireEvent.click(findButton("Import from ESI file"));
        picker.selectFiles([fakePickedFile(name, contents)]);
      };

      afterEach(() => vi.restoreAllMocks());

      it("should add the commands that the device runs before SAFE-OP", async () => {
        const slave = await setup(SIRIUS);
        importFile("sirius.xml", ESI);
        await screen.findByText("Imported 2 startup parameters for SIRIUSe 8xAI");
        expect(
          screen.getByText("Skipped 4 that the Driver cannot write."),
        ).toBeTruthy();
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            OPERATION_MODE,
            EXCITATION,
          ]),
        );
      });

      it("should replace a parameter on the same object", async () => {
        const slave = await setup({
          ...SIRIUS,
          startupParameters: [FILTER, { ...OPERATION_MODE, value: 1, name: "" }],
        });
        importFile("sirius.xml", ESI);
        await screen.findByText(/^Imported 2 startup parameters/);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            FILTER,
            OPERATION_MODE,
            EXCITATION,
          ]),
        );
      });

      it("should leave out the object that holds the mode of the card", async () => {
        const slave = await setup({
          productCode: 252,
          revision: 0x00010000,
          settings: createDewesoftXSettings(false),
          inputs: [STRAIN_ENTRY],
        });
        importFile("stg.xml", ESI);
        await screen.findByText("Imported 1 startup parameter for IOLITEr 6xSTG");
        expect(
          screen.getByText("Left out the mode of the device at 0x8020:09."),
        ).toBeTruthy();
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            {
              index: 0x8020,
              subIndex: 10,
              dataType: "uint16",
              value: 3,
              name: "Bus2 mode",
            },
          ]),
        );
      });

      it("should name the devices of a file that has none for the slave", async () => {
        await setup({ productCode: 252, revision: 0x00020000 });
        importFile("other.xml", ESI);
        expect(
          await screen.findByText(
            "The ESI file lists no device with product code 0x00FC and revision " +
              "0x00020000. It is for IOLITEr 6xSTG, SIRIUSe 8xAI.",
          ),
        ).toBeTruthy();
        expect(screen.queryByRole("textbox", { name: "Index 1" })).toBeNull();
      });

      it("should say that a file lists no devices", async () => {
        await setup(SIRIUS);
        importFile("empty.xml", esiOf([]));
        expect(
          await screen.findByText(
            "The ESI file lists no device with product code 0x0066 and revision " +
              "0x01000001. It lists no devices.",
          ),
        ).toBeTruthy();
      });

      it("should keep the order of the writes to one object", async () => {
        const write = (
          subIndex: number,
          dataType: string,
          value: number,
          name: string,
        ) => ({
          index: 0x1c12,
          subIndex,
          dataType,
          value,
          name,
        });
        const slave = await setup({
          productCode: 0x67,
          revision: 1,
          startupParameters: [FILTER, write(0, "uint8", 1, "")],
        });
        importFile(
          "pdo.xml",
          esiOf([
            `<CoE>
              ${initCmd("PS", "#x1c12", "0", "00", "Clear")}
              ${initCmd("PS", "#x1c12", "1", "0016", "Assign")}
              ${initCmd("PS", "#x1c12", "0", "01", "Count")}
            </CoE>`,
          ]),
        );
        await screen.findByText(/^Imported 3 startup parameters/);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            FILTER,
            write(0, "uint8", 0, "Clear"),
            write(1, "uint16", 0x1600, "Assign"),
            write(0, "uint8", 1, "Count"),
          ]),
        );
      });

      it("should merge into the parameters as they are when the file opens", async () => {
        const slave = await setup({ ...SIRIUS, startupParameters: [FILTER] });
        const picker = interceptFilePicker();
        fireEvent.click(findButton("Import from ESI file"));
        fireEvent.click(screen.getByRole("button", { name: "Remove parameter 1" }));
        picker.selectFiles([fakePickedFile("sirius.xml", ESI)]);
        await screen.findByText(/^Imported 2 startup parameters/);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            OPERATION_MODE,
            EXCITATION,
          ]),
        );
      });

      it("should reject a file for another vendor", async () => {
        await setup(SIRIUS);
        importFile("other.xml", ESI.replace(VENDOR, "#x00000002"));
        expect(
          await screen.findByText(
            "The ESI file is not for vendor 0xDEBE50F7, the vendor of the device.",
          ),
        ).toBeTruthy();
      });

      it("should name three devices and others of a file with more", async () => {
        await setup({ productCode: 0x99, revision: 1 });
        importFile("many.xml", esiOf(["", "", "", ""]));
        expect(
          await screen.findByText(
            "The ESI file lists no device with product code 0x0099 and revision " +
              "0x00000001. It is for SIRIUSe 1, SIRIUSe 2, SIRIUSe 3, and others.",
          ),
        ).toBeTruthy();
      });

      it("should read a command on a catalog field as the type of the field", async () => {
        const slave = await setup({
          productCode: 0x67,
          revision: 1,
          settings: createSettingsDescription(),
        });
        importFile(
          "strain.xml",
          esiOf([
            `<CoE>${initCmd("PS", "#x8040", "#x1c", "0000a040", "Excitation")}</CoE>`,
          ]),
        );
        await screen.findByText(/^Imported 1 startup parameter /);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            {
              index: 0x8040,
              subIndex: 0x1c,
              dataType: "float32",
              value: 5,
              name: "Excitation",
            },
          ]),
        );
      });

      it("should skip a complete access command written as true", async () => {
        await setup({ productCode: 0x67, revision: 1 });
        const command = initCmd(
          "PS",
          "#x1c12",
          "0",
          "01001a16",
          "PDO assignment",
          ' CompleteAccess="true"',
        );
        importFile("complete.xml", esiOf([`<CoE>${command}</CoE>`]));
        await screen.findByText(/^Imported 0 startup parameters /);
        expect(
          screen.getByText("Skipped 1 that the Driver cannot write."),
        ).toBeTruthy();
      });

      it("should read a file in the encoding that its declaration names", async () => {
        const slave = await setup({ productCode: 0x67, revision: 1 });
        const command = initCmd("PS", "#x8050", "1", "01", "Offset in °C");
        const text = `<?xml version="1.0" encoding="ISO-8859-1"?>${esiOf([
          `<CoE>${command}</CoE>`,
        ])}`;
        importFile(
          "latin.xml",
          Uint8Array.from(text, (c) => c.charCodeAt(0)),
        );
        await screen.findByText(/^Imported 1 startup parameter /);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            {
              index: 0x8050,
              subIndex: 1,
              dataType: "uint8",
              value: 1,
              name: "Offset in °C",
            },
          ]),
        );
      });

      it("should read a UTF-16 file that starts with a byte order mark", async () => {
        const slave = await setup({ productCode: 0x67, revision: 1 });
        const text = `\uFEFF${esiOf([`<CoE>${initCmd("PS", "#x8050", "1", "01", "Gain")}</CoE>`])}`;
        const bytes = new Uint8Array(
          new Uint16Array(Array.from(text, (c) => c.charCodeAt(0))).buffer,
        );
        importFile("wide.xml", bytes);
        await screen.findByText(/^Imported 1 startup parameter /);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            { index: 0x8050, subIndex: 1, dataType: "uint8", value: 1, name: "Gain" },
          ]),
        );
      });

      it("should read a UTF-8 file with a byte order mark over its declaration", async () => {
        const slave = await setup({ productCode: 0x67, revision: 1 });
        const command = initCmd("PS", "#x8050", "1", "01", "Offset in °C");
        const text = `\uFEFF<?xml version="1.0" encoding="ISO-8859-1"?>${esiOf([
          `<CoE>${command}</CoE>`,
        ])}`;
        importFile("marked.xml", new TextEncoder().encode(text));
        await screen.findByText(/^Imported 1 startup parameter /);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            {
              index: 0x8050,
              subIndex: 1,
              dataType: "uint8",
              value: 1,
              name: "Offset in °C",
            },
          ]),
        );
      });

      it("should reject a file in an encoding that Synnax cannot read", async () => {
        await setup({ productCode: 0x67, revision: 1 });
        importFile("odd.xml", `<?xml version="1.0" encoding="EBCDIC-9"?>${esiOf([])}`);
        expect(
          await screen.findByText(
            "The ESI file uses EBCDIC-9, an encoding that Synnax cannot read.",
          ),
        ).toBeTruthy();
      });

      it("should import an 8-byte value that a number holds", async () => {
        const slave = await setup({ productCode: 0x67, revision: 1 });
        importFile(
          "count.xml",
          esiOf([
            `<CoE>${initCmd("PS", "#x8050", "1", "0100000000000000", "One")}</CoE>`,
          ]),
        );
        await screen.findByText(/^Imported 1 startup parameter /);
        await save();
        await waitFor(async () =>
          expect((await retrieve(slave.key)).startupParameters).toEqual([
            { index: 0x8050, subIndex: 1, dataType: "uint64", value: 1, name: "One" },
          ]),
        );
      });

      it("should neither import nor count the commands of other mailboxes", async () => {
        await setup({ productCode: 0x67, revision: 1 });
        importFile(
          "soe.xml",
          esiOf([
            `<CoE>${initCmd("PS", "#x8050", "1", "01", "CoE")}</CoE>
            <SoE>${initCmd("PS", "#x8051", "1", "01", "SoE")}</SoE>`,
          ]),
        );
        expect(
          await screen.findByText("Imported 1 startup parameter for SIRIUSe 1"),
        ).toBeTruthy();
      });

      it("should reject a file that is not XML", async () => {
        await setup(SIRIUS);
        importFile("notes.xml", "not xml <");
        expect(
          await screen.findByText("The file is not a valid ESI XML file."),
        ).toBeTruthy();
      });
    });

    it("should remove a parameter", async () => {
      const slave = await setup({ startupParameters: [FILTER] });
      fireEvent.click(screen.getByRole("button", { name: "Remove parameter 1" }));
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([]),
      );
    });
  });

  describe("settings", () => {
    const SAMPLE_RATE: ethercat.StartupParameter = {
      index: 0x8020,
      subIndex: 1,
      dataType: "uint16",
      value: 12,
      name: "",
    };

    it("should save a setting picked as a startup parameter", async () => {
      const settings = createSettingsDescription();
      const slave = await setup({ settings, startupParameters: [FILTER] });
      fireEvent.click(screen.getByRole("button", { name: "Sample rate" }));
      fireEvent.click(await screen.findByRole("option", { name: "1 kS/s" }));
      await save();
      await waitFor(async () => {
        const updated = await retrieve(slave.key);
        expect(updated.startupParameters).toEqual([FILTER, SAMPLE_RATE]);
        expect(updated.settings).toEqual(settings);
      });
    });

    it("should show the value that the slave holds for a setting not set", async () => {
      const settings = createSettingsDescription();
      settings.device[0].value = 4;
      await setup({ settings, startupParameters: [SAMPLE_RATE] });
      fireEvent.click(screen.getByRole("button", { name: "Clear 1 kS/s" }));
      expect(screen.getByRole("button", { name: "Sample rate" }).textContent).toBe(
        "20 kS/s",
      );
    });

    it("should show the value that the slave holds for a number not set", async () => {
      const settings = createSettingsDescription();
      settings.device[0] = { ...settings.device[0], options: undefined, value: 250 };
      await setup({ settings });
      expect(cell("Sample rate").placeholder).toBe("250");
    });

    it("should show the shortest form of a float that the slave holds", async () => {
      const settings = createSettingsDescription();
      settings.device[0] = {
        ...settings.device[0],
        name: "Excitation voltage",
        dataType: "float32",
        options: undefined,
        value: Math.fround(3.3),
      };
      await setup({ settings });
      expect(cell("Excitation voltage").placeholder).toBe("3.3");
    });

    it("should prompt for a setting whose held value has no option", async () => {
      const settings = createSettingsDescription();
      settings.device[0].value = 0;
      await setup({ settings });
      expect(await screen.findByText("Select sample rate")).toBeTruthy();
    });

    it("should keep an acronym in the name of a setting in its placeholder", async () => {
      const settings = createSettingsDescription();
      settings.device[0].name = "Module sample rate (DC sync)";
      await setup({ settings });
      expect(
        await screen.findByText("Select module sample rate (DC sync)"),
      ).toBeTruthy();
    });

    it("should show the name of the setting for a parameter with no name", async () => {
      await setup({
        settings: createSettingsDescription(),
        startupParameters: [SAMPLE_RATE],
      });
      expect(cell("Name 1").value).toBe("Sample rate");
    });

    it("should not store the name of a setting after its address changes", async () => {
      const slave = await setup({
        settings: createSettingsDescription(),
        startupParameters: [SAMPLE_RATE],
      });
      commit("Subindex 1", "0x02");
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([
          { ...SAMPLE_RATE, subIndex: 2 },
        ]),
      );
    });

    it("should keep the name that the user gave the parameter of a setting", async () => {
      const named = { ...SAMPLE_RATE, value: 4, name: "Rate" };
      const slave = await setup({
        settings: createSettingsDescription(),
        startupParameters: [named],
      });
      fireEvent.click(screen.getByRole("button", { name: "Sample rate 20 kS/s" }));
      fireEvent.click(await screen.findByRole("option", { name: "1 kS/s" }));
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([
          { ...named, value: 12 },
        ]),
      );
    });

    it("should remove the startup parameter of a cleared setting", async () => {
      const slave = await setup({
        settings: createSettingsDescription(),
        startupParameters: [SAMPLE_RATE, FILTER],
      });
      fireEvent.click(screen.getByRole("button", { name: "Clear 1 kS/s" }));
      await save();
      await waitFor(async () =>
        expect((await retrieve(slave.key)).startupParameters).toEqual([FILTER]),
      );
    });
  });

  describe("restart", () => {
    const RESTART = "Save and restart tasks";

    const createRunningRead = async (slave: ethercat.slave.Slave) => {
      const rack = await client.racks.retrieve({ key: slave.rack });
      const read = await rack.createTask({
        name: uniqueName("ecat_read"),
        type: EtherCAT.Task.READ_TYPE,
        config: EtherCAT.Task.READ_SCHEMAS.config.parse({
          channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY)],
        }),
      });
      await reportTaskRunning(client, read);
      return read;
    };

    it("should save, then restart only the tasks on the bus", async () => {
      const slave = await setup();
      const read = await createRunningRead(slave);
      const elsewhere = await createBusSlave(
        client,
        await createMaster(client, slave.rack),
      );
      const other = await createRunningRead(elsewhere);
      const driver = await answerCommandsUntil(client, [read, other], "start");
      const name = uniqueName("renamed");
      fireEvent.change(nameInput(), { target: { value: name } });
      await screen.findByText(RESTART);
      await save(RESTART);
      const commands = await driver.answered;
      expect(commands.map((c) => [c.task, c.type])).toEqual([
        [read.key, "stop"],
        [read.key, "start"],
      ]);
      expect((await retrieve(slave.key)).name).toBe(name);
    });

    it("should stop no task for a save that fails validation", async () => {
      const slave = await setup();
      const read = await createRunningRead(slave);
      const driver = await answerCommandsUntil(client, [read], "start");
      fireEvent.change(identifierInput(), { target: { value: "1x" } });
      await screen.findByText(RESTART);
      await save(RESTART);
      await screen.findByText(IDENTIFIER_FORMAT_ERROR);
      const identifier = createIdentifier();
      fireEvent.change(identifierInput(), { target: { value: identifier } });
      await save(RESTART);
      // A stop from the first save would arrive before the start of the second.
      expect((await driver.answered).map((c) => c.type)).toEqual(["stop", "start"]);
      expect((await retrieve(slave.key)).identifier).toBe(identifier);
    });

    it("should restart a running write task on the bus", async () => {
      const slave = await setup({ outputs: [CONTROL_ENTRY] });
      const rack = await client.racks.retrieve({ key: slave.rack });
      const write = await rack.createTask({
        name: uniqueName("ecat_write"),
        type: EtherCAT.Task.WRITE_TYPE,
        config: EtherCAT.Task.WRITE_SCHEMAS.config.parse({
          channels: [EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)],
        }),
      });
      await reportTaskRunning(client, write);
      const driver = await answerCommandsUntil(client, [write], "start");
      await screen.findByText(RESTART);
      await save(RESTART);
      expect((await driver.answered).map((c) => c.type)).toEqual(["stop", "start"]);
    });

    it("should start the tasks again and give the reason when a stop fails", async () => {
      let statuses: Status.NotificationSpec[] = [];
      const slave = await setup({ onStatuses: (s) => (statuses = s) });
      const read = await createRunningRead(slave);
      const stop = await answerNextCommand(client, read, {
        type: "stop",
        variant: "error",
        message: "Failed to stop task",
        description: "Slave 2 did not answer.",
      });
      const start = await answerNextCommand(client, read, { type: "start" });
      await screen.findByText(RESTART);
      await save(RESTART);
      await stop.answered;
      await start.answered;
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            variant: "error",
            message: "Failed to restart tasks",
            description: "Failed to stop task. Slave 2 did not answer.",
          }),
        ),
      );
    });

    it("should offer a restart for a slave that is not configured", async () => {
      const slave = await setup({ configured: false });
      const other = await createBusSlave(
        client,
        await client.ethercat.masters.retrieve({ key: slave.master }),
      );
      await createRunningRead(other);
      expect(await screen.findByText(RESTART)).toBeTruthy();
    });

    it("should offer no restart once no task on the bus runs", async () => {
      const slave = await setup();
      const read = await createRunningRead(slave);
      expect(await screen.findByText(RESTART)).toBeTruthy();
      await reportTaskStopped(client, read);
      await waitFor(() => expect(screen.queryByText(RESTART)).toBeNull());
    });
  });

  describe("setup", () => {
    it("should offer to switch a card that sends data only DewesoftX reads", async () => {
      await setup({
        settings: createDewesoftXSettings(true),
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
      });
      expect(
        await screen.findByText("Only DewesoftX can use this device"),
      ).toBeTruthy();
      expect(
        screen.getByText("Switch it to Synnax before you use it in a task."),
      ).toBeTruthy();
      expect(
        await screen.findByRole("button", { name: "Switch to Synnax" }),
      ).toBeTruthy();
    });

    const createEditor = async (update: resource.ID) =>
      await createTestClientWithGrants(client, {
        retrieve: [
          ethercat.slave.TYPE_RESOURCE_ID,
          ethercat.master.TYPE_RESOURCE_ID,
          rack.TYPE_RESOURCE_ID,
          status.TYPE_RESOURCE_ID,
          task.TYPE_RESOURCE_ID,
        ],
        update: [update],
      });

    it("should offer the switch to a user who can update only devices", async () => {
      await setup({
        settings: createDewesoftXSettings(true),
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
        as: await createEditor(ethercat.slave.TYPE_RESOURCE_ID),
      });
      expect(
        await screen.findByRole("button", { name: "Switch to Synnax" }),
      ).toBeTruthy();
    });

    it("should not offer the switch to a user who can update only tasks", async () => {
      await setup({
        settings: createDewesoftXSettings(true),
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
        as: await createEditor(task.TYPE_RESOURCE_ID),
      });
      expect(
        await screen.findByText("Only DewesoftX can use this device"),
      ).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    it("should show the held settings of a card that DewesoftX sets up and hide its startup parameters", async () => {
      const settings = createDewesoftXSettings(true, 2);
      settings.device = settings.device.map((f) => ({ ...f, value: 12 }));
      await setup({ settings, inputs: [STRAIN_ENTRY] });
      expect(await screen.findByText("DewesoftX sets up this device")).toBeTruthy();
      const rate = screen.getByRole("button", { name: /^Sample rate/ });
      expect(rate.getAttribute("aria-disabled")).toBe("true");
      expect(rate.textContent).toContain("1 kS/s");
      expect(
        screen.getByText("DewesoftX sets these values. Synnax does not change them."),
      ).toBeTruthy();
      expect(screen.queryByText("Startup parameters")).toBeNull();
      expect(
        await screen.findByRole("button", { name: "Switch to Synnax" }),
      ).toBeTruthy();
    });

    it("should open the setup docs from the note of a card that DewesoftX sets up", async () => {
      const open = vi.spyOn(window, "open").mockReturnValue(null);
      await setup({
        settings: createDewesoftXSettings(true, 2),
        inputs: [STRAIN_ENTRY],
      });
      await screen.findByText("DewesoftX sets up this device");
      fireEvent.click(findButton("What does this mean?"));
      expect(open).toHaveBeenCalledWith(
        "https://docs.synnaxlabs.com/reference/hardware/ethercat/dewesoft#set-up-a-module-in-synnax",
        "_blank",
        "noopener,noreferrer",
      );
      open.mockRestore();
    });

    it("should ask for bus 1 for a standalone card on bus 2", async () => {
      await setup({
        settings: createDewesoftXSettings(false, 2),
        inputs: [STRAIN_ENTRY],
      });
      expect(await screen.findByText("Connected to EtherCAT bus 2 IN")).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    const SWITCHED_AT = 1_763_070_000_000_000_000;

    /** Returns the settings with a catalog that marks no entry. */
    const unmarked = (settings: ethercat.slave.Settings): ethercat.slave.Settings => ({
      ...settings,
      channels: createSettingsDescription().channels,
    });

    /**
     * Opens the card, by default one only DewesoftX can use, and clicks the switch.
     * Returns the slave and the statuses that the Console shows.
     */
    const clickSwitch = async (
      answer: Omit<CommandAnswer, "type"> = {},
      card: Pick<SetupArgs, "settings" | "inputs"> = {
        settings: createDewesoftXSettings(true),
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
      },
    ) => {
      let statuses: Status.NotificationSpec[] = [];
      const slave = await setup({ ...card, onStatuses: (s) => (statuses = s) });
      const rack = await client.racks.retrieve({ key: slave.rack });
      const scan = await rack.createTask({
        name: uniqueName("ecat_scan"),
        type: EtherCAT.Device.HARDWARE.scanType,
        config: {},
      });
      const driver = await answerNextCommand(client, scan, {
        ...answer,
        type: "set_standalone",
      });
      fireEvent.click(await screen.findByRole("button", { name: "Switch to Synnax" }));
      expect(await driver.answered).toMatchObject({ args: { device: slave.key } });
      return { slave, statuses: () => statuses };
    };

    /** Saves the settings that a scan reads from the card after the switch. */
    const scanSwitched = async (
      slave: ethercat.slave.Slave,
      settings = createDewesoftXSettings(false),
    ) => {
      // An action carries its value in the snake case of the Core.
      const { path, convert } = caseconv.camelToSnakePath(["settings"], {
        schema: ethercat.slave.slaveZ,
      });
      await client.ethercat.slaves.dispatch(slave.key, [
        ethercat.slave.set({ path, value: convert(settings) }),
        ethercat.slave.set({ path: ["switched_at"], value: SWITCHED_AT }),
      ]);
    };

    it("should show the answer of the Driver in the statuses", async () => {
      const { statuses } = await clickSwitch({
        message: "Switched the card to Synnax only",
        description: "The device in slot 1 runs Synnax only now.",
      });
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            variant: "success",
            message: "Switched the card to Synnax only",
            description: "The device in slot 1 runs Synnax only now.",
          }),
        ),
      );
    });

    it("should hide the switch once the Driver answers, before the next scan", async () => {
      const { statuses } = await clickSwitch();
      await waitFor(() => expect(statuses()).toHaveLength(1));
      expect(screen.getByText("Only DewesoftX can use this device")).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    it("should warn of a switch that the card did not save in the statuses", async () => {
      const { statuses } = await clickSwitch({
        variant: "warning",
        message: "Switched the card to Synnax until a power restart",
        description: "The device in slot 1 did not save the switch.",
      });
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            variant: "warning",
            message: "Switched the card to Synnax until a power restart",
          }),
        ),
      );
    });

    it("should keep the power restart status of a card whose catalog marks no entry after the next scan", async () => {
      const { slave } = await clickSwitch(
        { description: "Restart the power of the device in slot 1 to finish." },
        { settings: unmarked(createDewesoftXSettings(true)), inputs: [STRAIN_ENTRY] },
      );
      const description =
        "Synnax cannot tell if the switch took effect until the device restarts. " +
        "Restart the power of the device.";
      await createWarningStatus(
        client,
        slave,
        "Waiting for a power restart",
        description,
      );
      await scanSwitched(slave, unmarked(createDewesoftXSettings(false)));
      expect(await screen.findByText("Waiting for a power restart")).toBeTruthy();
      expect(screen.getByText(description)).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    it("should offer the switch for a card that left Synnax mode after a switch", async () => {
      const slave = await setup({
        settings: {
          ...createDewesoftXSettings(false),
          mode: {
            index: 0x8020,
            subIndex: 9,
            value: 3,
            shared: false,
            bus: 1,
            switch: [
              { index: 0x8020, subIndex: 9, dataType: "uint16", value: 0, name: "" },
            ],
          },
        },
        inputs: [STRAIN_ENTRY],
        switchedAt: SWITCHED_AT,
      });
      const description =
        "The device was switched to Synnax at 2025-11-13 21:40 UTC, and then went to " +
        "another mode. Switch it to Synnax again in Configure.";
      await createWarningStatus(client, slave, "Left Synnax mode", description);
      expect(await screen.findByText("Left Synnax mode")).toBeTruthy();
      expect(screen.getByText(description)).toBeTruthy();
      expect(
        await screen.findByRole("button", { name: "Switch to Synnax" }),
      ).toBeTruthy();
    });

    it("should show code in the description of a device status as code", async () => {
      const slave = await setup({
        settings: createDewesoftXSettings(true),
        inputs: [STRAIN_ENTRY],
        switchedAt: SWITCHED_AT,
      });
      await createWarningStatus(
        client,
        slave,
        "Waiting for a power restart",
        "Set `0x8020:09` to 3 in Configure.",
      );
      expect((await screen.findByRole("code")).textContent).toBe("0x8020:09");
    });

    it("should not offer the switch for a disconnected card that left Synnax mode", async () => {
      const slave = await setup({
        settings: {
          ...createDewesoftXSettings(false),
          mode: {
            index: 0x8020,
            subIndex: 9,
            value: 3,
            shared: false,
            bus: 1,
            switch: [
              { index: 0x8020, subIndex: 9, dataType: "uint16", value: 0, name: "" },
            ],
          },
        },
        inputs: [STRAIN_ENTRY],
        switchedAt: SWITCHED_AT,
      });
      await createWarningStatus(client, slave, "Device disconnected", "", false);
      expect(await screen.findByText("Device disconnected")).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    it("should not offer the switch for a disconnected card that DewesoftX sets up", async () => {
      const slave = await setup({
        settings: createDewesoftXSettings(true),
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
      });
      expect(
        await screen.findByRole("button", { name: "Switch to Synnax" }),
      ).toBeTruthy();
      await createWarningStatus(client, slave, "Device disconnected", "", false);
      await waitFor(() => expect(screen.queryByText("Switch to Synnax")).toBeNull());
      expect(screen.getByText("Only DewesoftX can use this device")).toBeTruthy();
    });

    it("should show why the card did not switch", async () => {
      await clickSwitch({ variant: "error", message: "Slave 3 refused the switch" });
      expect(await screen.findByText(/Slave 3 refused the switch/)).toBeTruthy();
      expect(screen.queryByText("Waiting for a power restart")).toBeNull();
    });

    it("should ask for a power restart for a switched card that sends DewesoftX data", async () => {
      const slave = await setup({
        settings: createDewesoftXSettings(false),
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
      });
      await createWarningStatus(
        client,
        slave,
        "Waiting for a power restart",
        "Restart the power of the device.",
      );
      expect(await screen.findByText("Waiting for a power restart")).toBeTruthy();
      expect(screen.getByText("Restart the power of the device.")).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    it("should offer no switch for a card whose mode the scan did not read", async () => {
      await setup({
        settings: { ...createDewesoftXSettings(true), mode: undefined },
        inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
      });
      expect(
        await screen.findByText("Only DewesoftX can use this device"),
      ).toBeTruthy();
      expect(screen.queryByText("Switch to Synnax")).toBeNull();
    });

    it("should show the status of a card on bus 2 after the next scan of its switch", async () => {
      const { slave } = await clickSwitch(
        {},
        {
          settings: createDewesoftXSettings(true, 2),
          inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY],
        },
      );
      const description =
        "Connect Synnax to EtherCAT bus 1 IN, then restart the power of the device.";
      await createWarningStatus(
        client,
        slave,
        "Waiting for a power restart",
        description,
      );
      await scanSwitched(slave, createDewesoftXSettings(false, 2));
      expect(await screen.findByText("Waiting for a power restart")).toBeTruthy();
      expect(screen.getByText(description)).toBeTruthy();
    });
  });

  it.each([
    { width: 1110, columns: "stacked" },
    { width: 1280, columns: "side by side" },
  ])("should fit its columns $columns at $width px", async ({ width, columns }) => {
    await setViewport(width, 800);
    await setup();
    const [first, second] = screen
      .getByRole("dialog")
      .querySelectorAll<HTMLElement>(".lyra-form-sections");
    expect(second.offsetTop > first.offsetTop).toBe(columns === "stacked");
    expect(second.scrollWidth).toBe(second.clientWidth);
  });

  describe("actions", () => {
    it("should create a read task for a new slave only after it saves", async () => {
      const identifier = createIdentifier();
      const slave = await setup({
        configured: false,
        useOpen: useConfigureWithActionsModal,
        inputs: [STRAIN_ENTRY],
      });
      fireEvent.change(identifierInput(), { target: { value: identifier } });
      await save("Save and create read task");
      await waitFor(() => expect(onCreateReadTask).toHaveBeenCalledWith(slave.key));
      expect((await retrieve(slave.key)).identifier).not.toEqual("");
    });

    it("should create a write task for a new slave with outputs", async () => {
      const identifier = createIdentifier();
      const slave = await setup({
        configured: false,
        useOpen: useConfigureWithActionsModal,
        outputs: [CONTROL_ENTRY],
      });
      expect(screen.queryByText("Save and create read task")).toBeNull();
      fireEvent.change(identifierInput(), { target: { value: identifier } });
      await save("Save and create write task");
      await waitFor(() => expect(onCreateWriteTask).toHaveBeenCalledWith(slave.key));
      expect(onCreateReadTask).not.toHaveBeenCalled();
      expect((await retrieve(slave.key)).identifier).not.toEqual("");
    });

    it.each([1280, 700])(
      "should fit in the width of the other steps of the connect flow at %i px",
      async (width) => {
        await setViewport(width, 800);
        const get = (selector: string): HTMLElement =>
          getBySelector(screen.getByRole("dialog"), selector);
        const { unmount } = await renderModalOpener(useConnectStepModal, []);
        const { offsetWidth } = get(".lyra-dialog__dialog");
        unmount();
        await setup({ useOpen: useConfigureWithActionsModal });
        expect(get(".lyra-dialog__dialog").offsetWidth).toBe(offsetWidth);
        const { scrollWidth, clientWidth } = get(".lyra-modal__body");
        expect(scrollWidth).toBe(clientWidth);
      },
    );

    it("should not offer a read task for a configured slave", async () => {
      await setup({ useOpen: useConfigureWithActionsModal });
      expect(findButton("Back")).toBeTruthy();
      expect(screen.queryByText("Save and create read task")).toBeNull();
    });

    it("should hold Back while the slave saves", async () => {
      const slave = await setup({
        configured: false,
        useOpen: useConfigureWithActionsModal,
      });
      fireEvent.change(identifierInput(), { target: { value: createIdentifier() } });
      fireEvent.click(findButton("Save"));
      await waitFor(() =>
        expect(findButton("Back").getAttribute("aria-disabled")).toBe("true"),
      );
      await waitFor(async () =>
        expect((await retrieve(slave.key)).identifier).not.toEqual(""),
      );
    });

    it("should go back without saving", async () => {
      const slave = await setup({
        configured: false,
        useOpen: useConfigureWithActionsModal,
      });
      fireEvent.change(identifierInput(), { target: { value: "slave_1" } });
      fireEvent.click(findButton("Back"));
      expect(onBack).toHaveBeenCalledOnce();
      expect((await retrieve(slave.key)).identifier).toEqual("");
    });
  });
});
