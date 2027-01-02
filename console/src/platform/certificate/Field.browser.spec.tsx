// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { certificate, type rack, type Synnax, task } from "@synnaxlabs/client";
import {
  CERTIFICATE,
  createTestClient,
  holdRequests,
} from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Status } from "@synnaxlabs/lyra/status";
import { computed, resolve, treatment } from "@synnaxlabs/lyra/styletest";
import { deep, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, assert, describe, expect, it, type Mock, vi } from "vitest";
import * as z from "zod";

import { Certificate } from "@/platform/certificate";
import {
  createFileRack,
  createListing,
  serveListings,
} from "@/platform/file-browser/testutil";
import {
  createFile,
  fakeFileEntry,
  FileDragSource,
  fireFileDrop,
  startFileDrag,
} from "@/platform/fs/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { Secret } from "@/platform/secret";
import {
  awaitGranted,
  captureBrowserDownloads,
  CaptureStatuses,
  createConsoleWrapper,
  createTestClientWithGrants,
  fakePickedFile,
  findDialogTriggerByText,
  getBySelector,
  getIconButton,
  interceptFilePicker,
  queryIconButton,
} from "@/testutil";

const client = createTestClient();

const SECRETS_DIR = "/etc/synnax/secrets";

const created: certificate.Key[] = [];

afterEach(async () => {
  cleanup();
  vi.restoreAllMocks();
  await client.certificates.delete(created.splice(0));
});

const DER = Uint8Array.from(
  atob(CERTIFICATE.pem.replace(/-----(BEGIN|END) CERTIFICATE-----|\s/g, "")),
  (c) => c.charCodeAt(0),
);

const createStored = async (
  name: string = uniqueName("certificate"),
): Promise<certificate.StoredCertificate> => {
  const c = await client.certificates.create({
    name,
    source: "stored",
    pem: CERTIFICATE.pem,
  });
  created.push(c.key);
  assert(c.source === "stored");
  return c;
};

const schema = z.object({ certificate: z.string().optional() });

const path = deep.path<z.infer<typeof schema>>();

interface FixtureProps {
  value: string;
  defaultName: string;
  rack: rack.Key;
  onChange: (key?: string) => void;
  mode?: Form.Mode;
  allowNone?: boolean;
  privateKeyRequired?: boolean;
}

const Fixture = ({
  value,
  defaultName,
  rack,
  onChange,
  mode,
  allowNone,
  privateKeyRequired,
}: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    mode,
    values: { certificate: value },
    onChange: ({ values }) => onChange(values.certificate),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <Certificate.Field
        path={path.certificate}
        defaultName={defaultName}
        rack={rack}
        allowNone={allowNone}
        privateKeyRequired={privateKeyRequired}
      />
    </Form.Form>
  );
};
Fixture.displayName = "Fixture";

interface RenderedField {
  defaultName: string;
  onChange: Mock<(key?: string) => void>;
  statuses: Status.NotificationSpec[];
  /** Renders the field again with another rack, as when the device's rack changes. */
  setRack: (rack: rack.Key) => void;
}

interface RenderOptions {
  as?: Synnax;
  mode?: Form.Mode;
  rack?: rack.Key;
  allowNone?: boolean;
  privateKeyRequired?: boolean;
  width?: string;
  defaultName?: string;
}

const renderField = async (
  value: string = "",
  {
    as = client,
    mode,
    rack = 0,
    allowNone,
    privateKeyRequired,
    width,
    defaultName = uniqueName("default"),
  }: RenderOptions = {},
): Promise<RenderedField> => {
  const onChange = vi.fn<(key?: string) => void>();
  const statuses: Status.NotificationSpec[] = [];
  const { wrapper } = await createConsoleWrapper({ client: as });
  const content = (fieldRack: rack.Key): ReactElement => (
    <Haul.Provider>
      <FileDragSource />
      <div style={{ width }}>
        <Fixture
          value={value}
          defaultName={defaultName}
          rack={fieldRack}
          onChange={onChange}
          mode={mode}
          allowNone={allowNone}
          privateKeyRequired={privateKeyRequired}
        />
      </div>
      <Modals.Stack />
      <CaptureStatuses
        onStatuses={(next) => statuses.splice(0, statuses.length, ...next)}
      />
    </Haul.Provider>
  );
  const { rerender } = render(content(rack), { wrapper });
  return {
    defaultName,
    onChange,
    statuses,
    setRack: (next) => rerender(content(next)),
  };
};

const open = async (shown: string): Promise<void> => {
  fireEvent.click(await findDialogTriggerByText(shown));
};

const openCreate = async (): Promise<void> => {
  await open("Select a certificate");
  fireEvent.click(await screen.findByText("Create certificate"));
  await screen.findByLabelText("Certificate name");
};

// A required field's label ends in an asterisk.
const getPEMInput = (label: string): HTMLElement =>
  screen.getByRole("textbox", { name: new RegExp(`^${label}( \\*)?$`) });

const typeInto = (label: string, value: string): void => {
  fireEvent.change(getPEMInput(label), { target: { value } });
};

// Saves the create dialog and returns the stored certificate that the field selected.
const saveCreated = async (
  onChange: Mock<(key?: string) => void>,
): Promise<certificate.StoredCertificate> => {
  fireEvent.click(findButton("Create"));
  const key = await waitFor(() => {
    const [last] = onChange.mock.lastCall ?? [];
    if (last == null) throw new Error("the field did not change");
    return last;
  });
  created.push(key);
  const c = await client.certificates.retrieve(key);
  assert(c.source === "stored");
  return c;
};

// Pairs each term of the details card with its value.
const readDetails = (): Record<string, string> => {
  const terms = screen.getAllByRole("term");
  const values = screen.getAllByRole("definition");
  return Object.fromEntries(
    terms.map((term, i) => [term.textContent, values[i].textContent.trim()]),
  );
};

const showDetails = async (): Promise<void> => {
  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  await screen.findAllByRole("term");
};

const openDownload = async (): Promise<void> => {
  await showDetails();
  fireEvent.click(getIconButton(document.body, "download"));
  await screen.findByRole("dialog", { name: "Download certificate" });
};

const summaryOf = (c: certificate.Certificate): string => {
  const summary = Secret.Validity.summarizeCertificate(c, TimeStamp.now());
  if (summary == null) throw new Error(`${c.name} has no details`);
  return summary.text;
};

interface TriggerLayout {
  name: HTMLElement;
  /** The space between the parts of the trigger. */
  gap: number;
  /** The space between the name and the expiry. */
  beforeExpiry: number;
  /** The space between the expiry and the caret. */
  afterExpiry: number;
  /** The space between the caret and the inside edge of the trigger. */
  afterCaret: number;
}

const measureTrigger = async (
  c: certificate.StoredCertificate,
): Promise<TriggerLayout> => {
  const trigger = await findDialogTriggerByText(c.name);
  const name = within(trigger).getByText(c.name);
  const expiry = within(trigger).getByText(summaryOf(c)).getBoundingClientRect();
  const caret = getBySelector(trigger, ".lyra-caret-animated");
  const { left, width } = caret.getBoundingClientRect();
  // The caret is drawn smaller than its box, around the same center.
  const center = left + width / 2;
  const half = parseFloat(getComputedStyle(caret).width) / 2;
  const { columnGap, paddingRight, borderRightWidth } = getComputedStyle(trigger);
  const inside =
    trigger.getBoundingClientRect().right -
    parseFloat(paddingRight) -
    parseFloat(borderRightWidth);
  return {
    name,
    gap: parseFloat(columnGap),
    beforeExpiry: expiry.left - name.getBoundingClientRect().right,
    afterExpiry: center - half - expiry.right,
    afterCaret: inside - (center + half),
  };
};

const fingerprintOf = (c: certificate.Certificate): string => {
  assert(c.details != null);
  return c.details.sha256.toUpperCase().match(/.{2}/g)?.join(":") ?? "";
};

describe("Certificate.Field", () => {
  it("lists each certificate with its validity", async () => {
    const c = await createStored();
    await renderField();
    await open("Select a certificate");
    const option = await findOption("certificate", c.name);
    const name = "Options for Certificate";
    expect(screen.getByRole("dialog", { name })).toBeTruthy();
    expect(screen.getByRole("listbox", { name })).toBeTruthy();
    within(option).getByText(
      Secret.Validity.describeCertificate(c, TimeStamp.now()).text,
    );
  });

  it("shows no prompt to pick a certificate in preview", async () => {
    await renderField("", { mode: "preview" });
    await screen.findByText("None");
    expect(screen.queryByText("Select a certificate")).toBeNull();
  });

  it("shows that the certificate is not found for a key that names none", async () => {
    await renderField(uuid.create());
    await findDialogTriggerByText("Certificate not found");
  });

  it("shows that the certificate is unavailable to a user who cannot retrieve it", async () => {
    const c = await createStored();
    await renderField(c.key, { as: await createTestClientWithGrants(client) });
    await findDialogTriggerByText("Unavailable certificate");
    expect(screen.queryByText(c.name)).toBeNull();
  });

  it("sets the value to the key of the picked certificate and shows its name and expiry", async () => {
    const c = await createStored();
    const { onChange } = await renderField();
    await open("Select a certificate");
    fireEvent.click(await findOption("certificate", c.name));
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith(c.key));
    const trigger = await findDialogTriggerByText(c.name);
    expect(trigger.textContent).toBe(`${c.name}${summaryOf(c)}`);
  });

  it("shows the expiry of a certificate in the trigger and not under the field", async () => {
    const c = await createStored();
    await renderField(c.key);
    const trigger = await findDialogTriggerByText(c.name);
    const badge = within(trigger).getByText(summaryOf(c));
    expect(screen.getAllByText(summaryOf(c))).toEqual([badge]);
  });

  it.each([
    { name: "a wide select", width: "120rem", allowNone: false },
    { name: "a select with a clear button", width: "120rem", allowNone: true },
  ])("shows the expiry beside the caret in $name", async ({ width, allowNone }) => {
    const c = await createStored();
    await renderField(c.key, { width, allowNone });
    const { gap, afterExpiry, afterCaret } = await measureTrigger(c);
    expect(afterExpiry).toBeCloseTo(gap, 0);
    expect(afterCaret).toBeCloseTo(0, 0);
  });

  it.each([
    { name: "a wide select", width: "120rem" },
    { name: "a narrow select", width: "48rem" },
  ])("cuts a long name before the expiry in $name", async ({ width }) => {
    const c = await createStored(uniqueName("Plant floor certificate ".repeat(8)));
    await renderField(c.key, { width });
    const { name, gap, beforeExpiry, afterExpiry, afterCaret } =
      await measureTrigger(c);
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
    expect(beforeExpiry).toBeCloseTo(gap, 0);
    expect(afterExpiry).toBeCloseTo(gap, 0);
    expect(afterCaret).toBeCloseTo(0, 0);
  });

  it("shows the details of the certificate only while they are open", async () => {
    const c = await createStored();
    await renderField(c.key);
    await screen.findByRole("button", { name: "Details" });
    expect(screen.queryByRole("term")).toBeNull();
    await showDetails();
    expect(readDetails()).toEqual({
      Subject: c.details.subject,
      Issuer: c.details.issuer,
      Validity: Secret.Validity.describeCertificate(c, TimeStamp.now()).text,
      "SHA-256": fingerprintOf(c),
    });
    for (const value of [c.details.subject, fingerprintOf(c)])
      for (const el of screen.getAllByText(value))
        expect(treatment(el), value).toBe("prose");
    fireEvent.click(screen.getByRole("button", { name: "Details", expanded: true }));
    expect(screen.queryByRole("term")).toBeNull();
    screen.getByRole("button", { name: "Details", expanded: false });
  });

  it("clears the certificate on Delete when it allows none", async () => {
    const c = await createStored();
    const { onChange } = await renderField(c.key, { allowNone: true });
    fireEvent.keyDown(await findDialogTriggerByText(c.name), { key: "Delete" });
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith(undefined));
  });

  it("offers no clear when it does not allow none", async () => {
    const c = await createStored();
    await renderField(c.key);
    fireEvent.keyDown(await findDialogTriggerByText(c.name), { key: "Delete" });
    expect(screen.queryByLabelText(`Clear ${c.name}`)).toBeNull();
    expect(await findDialogTriggerByText(c.name)).toBeTruthy();
  });

  it("downloads the chain as PEM", async () => {
    const downloads = captureBrowserDownloads();
    const c = await createStored();
    await renderField(c.key);
    await openDownload();
    fireEvent.click(await screen.findByText("Download as PEM"));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${c.name}.pem`);
    expect(await downloads.blobs[0].text()).toBe(c.pem);
  });

  it("downloads the leaf as DER", async () => {
    const downloads = captureBrowserDownloads();
    const c = await createStored();
    await renderField(c.key);
    await openDownload();
    fireEvent.click(await screen.findByText("Download as DER"));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${c.name}.der`);
    const bytes = new Uint8Array(await downloads.blobs[0].arrayBuffer());
    expect(bytes).toEqual(DER);
  });

  it("shows the path of a file certificate under the field with no badge and no download", async () => {
    const r = await client.racks.create({ name: uniqueName("rack") });
    const c = await client.certificates.create({
      name: uniqueName("file"),
      source: "file",
      path: "/etc/synnax/client.crt",
      rack: r.key,
    });
    created.push(c.key);
    await renderField(c.key, { rack: r.key });
    await screen.findByText("/etc/synnax/client.crt");
    expect((await findDialogTriggerByText(c.name)).textContent).toBe(c.name);
    await showDetails();
    expect(readDetails()).toEqual({ Path: "/etc/synnax/client.crt" });
    expect(queryIconButton(document.body, "download")).toBeNull();
  });

  it("opens the create dialog named after the search", async () => {
    await renderField();
    await open("Select a certificate");
    const name = uniqueName("searched");
    fireEvent.change(await screen.findByPlaceholderText("Search certificates..."), {
      target: { value: name },
    });
    fireEvent.click(
      await screen.findByRole("option", { name: `Create certificate "${name}"` }),
    );
    expect(await screen.findByLabelText("Certificate name")).toHaveProperty(
      "value",
      name,
    );
  });

  it("hides the create option for a certificate name in another case", async () => {
    const c = await createStored();
    await renderField();
    await open("Select a certificate");
    fireEvent.change(await screen.findByPlaceholderText("Search certificates..."), {
      target: { value: `${c.name}x` },
    });
    await screen.findByRole("option", { name: `Create certificate "${c.name}x"` });
    await findOption("certificate", c.name, c.name.toUpperCase());
    expect(screen.queryByRole("option", { name: /^Create certificate/ })).toBeNull();
  });

  it("offers no new certificate to a user who cannot create certificates", async () => {
    const c = await createStored();
    const reader = await createTestClientWithGrants(client, {
      retrieve: [certificate.TYPE_RESOURCE_ID],
    });
    await awaitGranted(reader, certificate.TYPE_RESOURCE_ID, "retrieve");
    await renderField("", { as: reader });
    await open("Select a certificate");
    await findOption("certificate", c.name);
    expect(screen.queryByText("Create certificate")).toBeNull();
  });

  it("offers no file browser to a user who can update only tasks", async () => {
    const creator = await createTestClientWithGrants(client, {
      retrieve: [certificate.TYPE_RESOURCE_ID, task.TYPE_RESOURCE_ID],
      create: [certificate.TYPE_RESOURCE_ID],
      update: [task.TYPE_RESOURCE_ID],
    });
    await awaitGranted(creator, certificate.TYPE_RESOURCE_ID);
    const files = await createFileRack(client);
    await renderField("", { as: creator, rack: files.rack.key });
    await openCreate();
    fireEvent.click(await screen.findByText("File on Driver"));
    expect(await screen.findByLabelText(/^Certificate file/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Browse" })).toBeNull();
  });

  it("opens the create dialog with the default name and focuses the certificate", async () => {
    const { defaultName } = await renderField();
    await openCreate();
    expect(screen.getByLabelText("Certificate name")).toHaveProperty(
      "value",
      defaultName,
    );
    await waitFor(() =>
      expect(document.activeElement).toBe(getPEMInput("Certificate")),
    );
  });

  it("removes the space that a blank device name leaves in the default name", async () => {
    await renderField("", { defaultName: " client certificate" });
    await openCreate();
    expect(screen.getByLabelText("Certificate name")).toHaveProperty(
      "value",
      "client certificate",
    );
  });

  it("creates a certificate from pasted PEM with its key and selects it", async () => {
    const { defaultName, onChange } = await renderField();
    await openCreate();
    typeInto("Certificate", CERTIFICATE.pem);
    typeInto("Private key", CERTIFICATE.privateKeyPem);
    const c = await saveCreated(onChange);
    expect(c.name).toBe(defaultName);
    expect(c.privateKey).toBeDefined();
    await findDialogTriggerByText(defaultName);
  });

  it("creates a certificate with no key from a dropped DER file", async () => {
    const { onChange } = await renderField();
    await openCreate();
    startFileDrag();
    fireFileDrop(getPEMInput("Certificate"), [
      fakeFileEntry(createFile("server.der", DER)),
    ]);
    await waitFor(() =>
      expect(getPEMInput("Certificate")).toHaveProperty(
        "value",
        expect.stringContaining("-----BEGIN CERTIFICATE-----"),
      ),
    );
    const c = await saveCreated(onChange);
    expect(c.pem).toBe(CERTIFICATE.pem);
    expect(c.privateKey).toBeUndefined();
  });

  it("reads a dropped PEM file as it is", async () => {
    await renderField();
    await openCreate();
    startFileDrag();
    fireFileDrop(getPEMInput("Certificate"), [
      fakeFileEntry(createFile("server.crt", CERTIFICATE.pem)),
    ]);
    await waitFor(() =>
      expect(getPEMInput("Certificate")).toHaveProperty("value", CERTIFICATE.pem),
    );
  });

  it("refuses an empty certificate file", async () => {
    const { statuses } = await renderField();
    await openCreate();
    startFileDrag();
    fireFileDrop(getPEMInput("Certificate"), [
      fakeFileEntry(createFile("empty.crt", "")),
    ]);
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          message: "Failed to read file",
          description: '"empty.crt" is empty.',
        }),
      ),
    );
    expect(getPEMInput("Certificate")).toHaveProperty("value", "");
  });

  it("reads the key from a selected file", async () => {
    const picker = interceptFilePicker();
    const { onChange } = await renderField();
    await openCreate();
    typeInto("Certificate", CERTIFICATE.pem);
    const [, selectKey] = screen.getAllByText("Select file");
    fireEvent.click(selectKey);
    act(() =>
      picker.selectFiles([fakePickedFile("client.key", CERTIFICATE.privateKeyPem)]),
    );
    await waitFor(() =>
      expect(getPEMInput("Private key")).toHaveProperty(
        "value",
        CERTIFICATE.privateKeyPem,
      ),
    );
    const c = await saveCreated(onChange);
    expect(c.privateKey).toBeDefined();
  });

  it("leaves the key empty when a dropped key file is not PEM", async () => {
    const { statuses } = await renderField();
    await openCreate();
    startFileDrag();
    fireFileDrop(getPEMInput("Private key"), [
      fakeFileEntry(createFile("client.der", DER)),
    ]);
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          message: "Failed to read file",
          description: '"client.der" is not a PEM file.',
        }),
      ),
    );
    expect(getPEMInput("Private key")).toHaveProperty("value", "");
  });

  it("marks the certificate as required and requires it before it saves", async () => {
    const { onChange } = await renderField();
    await openCreate();
    expect(screen.getByRole("textbox", { name: "Certificate *" })).toHaveProperty(
      "placeholder",
      "",
    );
    expect(screen.getByRole("textbox", { name: "Private key" })).toHaveProperty(
      "placeholder",
      "None",
    );
    const border = (label: string): string =>
      computed(getPEMInput(label).closest(".console-pem-input")!, "border-top-color");
    act(() => getPEMInput("Certificate").focus());
    expect(border("Certificate")).toBe(resolve("var(--pluto-primary-z)"));
    act(() => getPEMInput("Certificate").blur());
    expect(border("Certificate")).toBe(border("Private key"));
    fireEvent.click(findButton("Create"));
    await screen.findByText("Certificate is required");
    act(() => getPEMInput("Certificate").blur());
    expect(border("Certificate")).toBe(resolve("var(--pluto-error-z)"));
    act(() => getPEMInput("Certificate").focus());
    expect(border("Certificate")).toBe(resolve("var(--pluto-primary-z)"));
    expect(border("Private key")).not.toBe(border("Certificate"));
    expect(onChange).not.toHaveBeenCalled();
  });

  it("shows a taken name at the name field and not in a toast", async () => {
    const existing = await createStored();
    const { onChange, statuses } = await renderField();
    await openCreate();
    const name = screen.getByLabelText("Certificate name");
    fireEvent.change(name, { target: { value: existing.name } });
    typeInto("Certificate", CERTIFICATE.pem);
    fireEvent.click(findButton("Create"));
    await screen.findByText(`A certificate named ${existing.name} already exists`);
    expect(statuses).not.toContainEqual(expect.objectContaining({ variant: "error" }));
    fireEvent.change(name, { target: { value: uniqueName("certificate") } });
    await saveCreated(onChange);
  });

  it.each([
    [
      "text with no certificate",
      "not a certificate",
      "must be PEM text that starts with -----BEGIN CERTIFICATE-----",
    ],
    [
      "a private key",
      `${CERTIFICATE.pem}${CERTIFICATE.privateKeyPem}`,
      "contains a private key. Remove it, and keep only certificates.",
    ],
    [
      "a damaged certificate",
      "-----BEGIN CERTIFICATE-----\nZ2FyYmFnZQ==\n-----END CERTIFICATE-----",
      "is damaged or incomplete. Copy the whole certificate again.",
    ],
  ])("says at the certificate field that it refuses %s", async (_, pem, reason) => {
    const { onChange, statuses } = await renderField();
    await openCreate();
    typeInto("Certificate", pem);
    fireEvent.click(findButton("Create"));
    await screen.findByText(`Certificate ${reason}`);
    expect(statuses).not.toContainEqual(expect.objectContaining({ variant: "error" }));
    expect(onChange).not.toHaveBeenCalled();
  });

  it("says at the private key field that it holds no private key", async () => {
    const { onChange, statuses } = await renderField();
    await openCreate();
    typeInto("Certificate", CERTIFICATE.pem);
    typeInto("Private key", "not a key");
    fireEvent.click(findButton("Create"));
    await screen.findByText(
      "Private key must be PEM text with a line such as -----BEGIN PRIVATE KEY-----",
    );
    expect(statuses).not.toContainEqual(expect.objectContaining({ variant: "error" }));
    expect(onChange).not.toHaveBeenCalled();
  });

  it("requires a private key when the field requires one", async () => {
    const { onChange } = await renderField("", { privateKeyRequired: true });
    await openCreate();
    typeInto("Certificate", CERTIFICATE.pem);
    expect(screen.getByRole("textbox", { name: "Private key *" })).toHaveProperty(
      "placeholder",
      "",
    );
    fireEvent.click(findButton("Create"));
    await screen.findByText("Private key is required");
    expect(onChange).not.toHaveBeenCalled();
    typeInto("Private key", CERTIFICATE.privateKeyPem);
    const c = await saveCreated(onChange);
    expect(c.privateKey).toBeDefined();
  });

  it("requires a private key file for a file certificate when the field requires a key", async () => {
    const files = await createFileRack(client);
    await serveListings(client, files, [
      createListing({ secretsDir: SECRETS_DIR }),
      createListing({
        path: SECRETS_DIR,
        secret: true,
        entries: [
          { name: "client.key", path: `${SECRETS_DIR}/client.key`, kind: "file" },
        ],
      }),
    ]);
    const { onChange } = await renderField("", {
      rack: files.rack.key,
      privateKeyRequired: true,
    });
    await openCreate();
    fireEvent.click(await screen.findByText("File on Driver"));
    fireEvent.change(
      await screen.findByRole("textbox", { name: "Certificate file *" }),
      {
        target: { value: "/etc/ssl/client.crt" },
      },
    );
    await open("Select a file");
    await screen.findByRole("option", { name: "client.key" });
    expect(screen.queryByRole("option", { name: "No file" })).toBeNull();
    fireEvent.click(findButton("Create"));
    await screen.findByText("Private key file is required");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("holds Cancel while the certificate saves", async () => {
    const { onChange } = await renderField();
    const { release } = holdRequests(client, "/certificate/create");
    await openCreate();
    typeInto("Certificate", CERTIFICATE.pem);
    fireEvent.click(findButton("Create"));
    await waitFor(() =>
      expect(findButton("Cancel").getAttribute("aria-disabled")).toBe("true"),
    );
    fireEvent.click(findButton("Cancel"));
    release();
    const key = await waitFor(() => {
      const [last] = onChange.mock.lastCall ?? [];
      if (last == null) throw new Error("the field did not change");
      return last;
    });
    created.push(key);
  });

  it("leaves the value unchanged when the create dialog is canceled", async () => {
    const c = await createStored();
    const { onChange } = await renderField(c.key);
    await open(c.name);
    fireEvent.click(await screen.findByText("Create certificate"));
    fireEvent.click(findButton("Cancel"));
    await waitFor(() => expect(screen.queryByLabelText("Certificate name")).toBeNull());
    await act(async () => {});
    expect(onChange).not.toHaveBeenCalled();
    await findDialogTriggerByText(c.name);
  });

  it("shows a held file certificate of another rack as an error before its path", async () => {
    const [own, other] = await Promise.all([
      client.racks.create({ name: uniqueName("rack") }),
      client.racks.create({ name: uniqueName("rack") }),
    ]);
    const c = await client.certificates.create({
      name: uniqueName("file"),
      source: "file",
      path: "/etc/synnax/client.crt",
      rack: own.key,
    });
    created.push(c.key);
    const { setRack } = await renderField(c.key, { rack: own.key });
    const trigger = await findDialogTriggerByText(c.name);
    expect(screen.queryByText("File on another Driver")).toBeNull();
    setRack(other.key);
    const shown = await screen.findByText("File on another Driver");
    expect(shown.classList).toContain("lyra--status-error");
    expect(trigger.classList).toContain("lyra--status-error");
    expect(trigger.contains(shown)).toBe(false);
    screen.getByText("·");
    screen.getByText("/etc/synnax/client.crt");
  });

  it("offers no file to a field with no rack", async () => {
    await renderField();
    await openCreate();
    await screen.findByLabelText("Certificate name");
    expect(screen.queryByText("File on Driver")).toBeNull();
  });

  it("creates a file certificate with the details of the picked file", async () => {
    const stored = await createStored();
    const files = await createFileRack(client);
    await serveListings(client, files, [
      createListing({
        secretsDir: SECRETS_DIR,
        entries: [{ name: "/", path: "/", kind: "directory" }],
      }),
      createListing({
        path: "/",
        entries: [
          {
            name: "client.crt",
            path: "/client.crt",
            kind: "file",
            size: 1200,
            certificate: stored.details,
          },
        ],
      }),
      createListing({
        path: SECRETS_DIR,
        secret: true,
        entries: [
          { name: "client.key", path: `${SECRETS_DIR}/client.key`, kind: "file" },
        ],
      }),
    ]);
    const { defaultName, onChange } = await renderField("", { rack: files.rack.key });
    await openCreate();
    fireEvent.click(await screen.findByText("File on Driver"));
    fireEvent.click(await screen.findByRole("button", { name: "Browse" }));
    fireEvent.doubleClick(await screen.findByText("/"));
    fireEvent.doubleClick(await screen.findByText("client.crt"));
    await screen.findByText(new RegExp(`^${stored.details.subject} · Expires `));
    await open("No file");
    fireEvent.click(await screen.findByRole("option", { name: "client.key" }));
    fireEvent.click(findButton("Create"));
    const key = await waitFor(() => {
      const [last] = onChange.mock.lastCall ?? [];
      if (last == null) throw new Error("the field did not change");
      return last;
    });
    created.push(key);
    expect(await client.certificates.retrieve({ key })).toEqual(
      expect.objectContaining({
        name: defaultName,
        source: "file",
        path: "/client.crt",
        privateKeyFile: "client.key",
        details: expect.objectContaining({ sha256: stored.details.sha256 }),
      }),
    );
  });

  it("saves no details for a path typed by hand", async () => {
    const files = await createFileRack(client);
    await serveListings(client, files, [createListing({ secretsDir: SECRETS_DIR })]);
    const { onChange } = await renderField("", { rack: files.rack.key });
    await openCreate();
    fireEvent.click(await screen.findByText("File on Driver"));
    fireEvent.change(getPEMInput("Certificate file"), {
      target: { value: "/etc/ssl/certs/client.crt" },
    });
    fireEvent.click(findButton("Create"));
    const key = await waitFor(() => {
      const [last] = onChange.mock.lastCall ?? [];
      if (last == null) throw new Error("the field did not change");
      return last;
    });
    created.push(key);
    const c = await client.certificates.retrieve({ key });
    assert(c.source === "file");
    expect(c.path).toBe("/etc/ssl/certs/client.crt");
    expect(c.details).toBeUndefined();
    expect(c.privateKeyFile).toBeUndefined();
  });

  it("marks the certificate file as required and requires it for a file certificate", async () => {
    const files = await createFileRack(client);
    await serveListings(client, files, [createListing({ secretsDir: SECRETS_DIR })]);
    const { onChange } = await renderField("", { rack: files.rack.key });
    await openCreate();
    fireEvent.click(await screen.findByText("File on Driver"));
    await screen.findByRole("textbox", { name: "Certificate file *" });
    fireEvent.click(findButton("Create"));
    await screen.findByText("Certificate file is required");
    expect(onChange).not.toHaveBeenCalled();
  });
  it("lists stored certificates and the file certificates of its rack, not of another", async () => {
    const [own, other] = await Promise.all([
      client.racks.create({ name: uniqueName("rack") }),
      client.racks.create({ name: uniqueName("rack") }),
    ]);
    const prefix = uniqueName("rack certificate");
    const createFile = async (
      r: rack.Rack,
      name: string,
    ): Promise<certificate.Certificate> => {
      const c = await client.certificates.create({
        name: `${prefix} ${name}`,
        source: "file",
        path: "/etc/ssl/client.crt",
        rack: r.key,
      });
      created.push(c.key);
      return c;
    };
    const onRack = await createFile(own, "own");
    const offRack = await createFile(other, "other");
    const stored = await createStored();
    await renderField("", { rack: own.key });
    await open("Select a certificate");
    await findOption("certificate", stored.name);
    fireEvent.change(screen.getByPlaceholderText("Search certificates..."), {
      target: { value: prefix },
    });
    await screen.findByRole("option", { name: new RegExp(onRack.name) });
    expect(screen.queryByRole("option", { name: new RegExp(offRack.name) })).toBeNull();
  });

  it("lists only the certificates with a private key when it requires one", async () => {
    const r = await client.racks.create({ name: uniqueName("rack") });
    const prefix = uniqueName("keyed certificate");
    const create = async (c: certificate.New): Promise<certificate.Certificate> => {
      const saved = await client.certificates.create(c);
      created.push(saved.key);
      return saved;
    };
    const file = {
      source: "file" as const,
      path: "/etc/a.crt",
      rack: r.key,
    };
    const keyed = await Promise.all([
      create({
        name: `${prefix} keyed stored`,
        source: "stored",
        pem: CERTIFICATE.pem,
        privateKeyPem: CERTIFICATE.privateKeyPem,
      }),
      create({ name: `${prefix} keyed file`, ...file, privateKeyFile: "a.key" }),
    ]);
    const bare = await Promise.all([
      create({ name: `${prefix} bare stored`, source: "stored", pem: CERTIFICATE.pem }),
      create({ name: `${prefix} bare file`, ...file }),
    ]);
    await renderField("", { rack: r.key, privateKeyRequired: true });
    await open("Select a certificate");
    fireEvent.change(screen.getByPlaceholderText("Search certificates..."), {
      target: { value: prefix },
    });
    for (const c of keyed)
      await screen.findByRole("option", { name: new RegExp(c.name) });
    for (const c of bare)
      expect(screen.queryByRole("option", { name: new RegExp(c.name) })).toBeNull();
  });
});
