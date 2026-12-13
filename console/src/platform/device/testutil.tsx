// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, rack, type resource, status, type Synnax, task } from "@synnaxlabs/client";
import { waitForStreamLive } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Menu as PMenu } from "@synnaxlabs/lyra/menu";
import type { Status } from "@synnaxlabs/lyra/status";
import { Access, Errors, Flux } from "@synnaxlabs/pluto";
import { deep, id, narrow, TimeSpan, verbs } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  render,
  type RenderOptions,
  type RenderResult,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, onTestFinished } from "vitest";
import * as z from "zod";

import { Analytics } from "@/platform/analytics";
import { wrapWithSink } from "@/platform/analytics/testutil";
import type {
  Adapter,
  ChangeIdentifierParams,
  Configurable,
  SaveParams,
} from "@/platform/device/adapter";
import { createChangeIdentifierMenuItem } from "@/platform/device/ChangeIdentifierMenuItem";
import { createConfigureMenuItem } from "@/platform/device/ConfigureMenuItem";
import type { Hardware } from "@/platform/device/integration";
import { Select, type SelectProps } from "@/platform/device/Select";
import { Modals } from "@/platform/modals";
import { createTaskStatus } from "@/platform/task/testutil";
import type { Tree } from "@/platform/tree";
import { createResource } from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  createConsoleWrapper,
  renderSuspended,
  type TestStore,
} from "@/testutil";

const path = deep.path<z.infer<typeof deviceFormSchema>>();

const { use: useTestDevice, useResult } = Flux.createRetrieve<
  { key: string },
  ni.device.Device
>({
  name: "Test device",
  retrieve: async ({ client, query }) => await client.ni.devices.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.ni.devices.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.ni.devices.watch(query).getCached(),
});

/** Retrieves a test device, which the NI device table stores. */
export const useTestDeviceResult = useResult;

const setFields = async (
  client: Synnax,
  key: string,
  change: Partial<Pick<ni.device.Device, "name" | "identifier">>,
): Promise<void> =>
  await client.ni.devices.dispatch(
    key,
    Object.entries(change).map(([path, value]) =>
      ni.device.set({ path: [path], value }),
    ),
  );

const useConfigurable = (key: string): Configurable => {
  const { name, identifier, alias } = useTestDevice({ key });
  return {
    key,
    name,
    identifier: identifier ?? "",
    location: alias,
    configured: identifier != null,
    suggestIdentifiers: (name) => [name.split(" ")[0]],
  };
};

/**
 * Binds the configure form and menu items to test devices of make `acme`. It suggests
 * the first word of the name as the identifier.
 */
export const ADAPTER: Adapter = {
  make: "acme",
  resourceID: ni.device.resourceID,
  use: useConfigurable,
  useSave: Flux.createUpdate<SaveParams>({
    name: "Test device",
    verbs: verbs.UPDATE,
    update: async ({ client, data }) => {
      const { key, name, identifier } = data;
      await setFields(client, key, { name, identifier });
      return data;
    },
  }).useUpdate,
  useChangeIdentifier: Flux.createUpdate<ChangeIdentifierParams>({
    name: "Test device identifier",
    verbs: { present: "change", past: "changed", participle: "changing" },
    update: async ({ client, data }) => {
      const { key, identifier } = data;
      await setFields(client, key, { identifier });
      return data;
    },
  }).useUpdate,
};

/** The configure menu item of devices of make `acme`. */
export const ConfigureMenuItem = createConfigureMenuItem(ADAPTER);

/** The change identifier menu item of devices of make `acme`. */
export const ChangeIdentifierMenuItem = createChangeIdentifierMenuItem({
  adapter: ADAPTER,
  icon: "Hardware",
});

export interface CreateGrantProbeProps {
  resource: resource.ID;
}

/**
 * Shows whether the client may create the resource, or "pending" while the query loads.
 * A spec waits for its text before it asserts that a gated action is absent.
 */
export const CreateGrantProbe = ({ resource }: CreateGrantProbeProps): ReactElement => {
  const { data } = Access.useResultGranted({ objects: resource, action: "create" });
  return <div>{`create granted:${data ?? "pending"}`}</div>;
};
CreateGrantProbe.displayName = "CreateGrantProbe";

export interface CreateTestDeviceOptions extends Partial<
  Pick<ni.device.New, "key" | "name" | "rack" | "identifier">
> {
  /** Whether the device has an identifier. Defaults to true. */
  configured?: boolean;
  /** Where the device sits. Defaults to "dev1". */
  location?: string;
}

const reportRackRunning = async (client: Synnax, r: rack.Rack): Promise<void> => {
  await client.statuses.set(
    status.create<typeof rack.statusDetailsZ>({
      owner: rack.resourceID(r.key),
      name: r.name,
      variant: "success",
      message: "Driver is running",
      details: { running: true },
    }),
  );
};

const HEARTBEAT_PERIOD = TimeSpan.seconds(1);

/**
 * Reports the rack as running at the rate of a Driver until the returned stop runs.
 * Stop ends the reports, waits for the one in flight, and rejects with the error of the
 * first report that failed.
 */
export const startRackHeartbeat = async (
  client: Synnax,
  r: rack.Rack,
): Promise<() => Promise<void>> => {
  await reportRackRunning(client, r);
  let tick: Promise<void> | null = null;
  let failure: Error | null = null;
  const interval = setInterval(() => {
    if (tick != null) return;
    tick = reportRackRunning(client, r)
      .catch((error: unknown) => {
        failure ??=
          error instanceof Error ? error : new Error(String(error), { cause: error });
      })
      .finally(() => {
        tick = null;
      });
  }, HEARTBEAT_PERIOD.milliseconds);
  return async () => {
    clearInterval(interval);
    await tick;
    if (failure != null) throw failure;
  };
};

/**
 * Creates a rack on the live Core whose Driver reports as running with the integration
 * until the test ends. A failed report fails the test. Call it inside a test.
 */
export const createRunningRack = async (
  client: Synnax,
  integration: string,
): Promise<rack.Rack> => {
  const r = await client.racks.create({
    name: uniqueName("rack"),
    integrations: [integration],
  });
  onTestFinished(await startRackHeartbeat(client, r));
  return r;
};

export interface CreateWarningScannerOptions {
  /** Why the scan fails. */
  description?: string;
  /** The data that the warning carries. */
  data?: unknown;
}

/** Creates a scanner on a running rack of the hardware, with a warning status. */
export const createWarningScanner = async (
  client: Synnax,
  hardware: Hardware,
  {
    description = "Cannot open en1 for raw Ethernet access.",
    data,
  }: CreateWarningScannerOptions = {},
): Promise<task.Task> => {
  const r = await createRunningRack(client, hardware.key);
  const scanner = await r.createTask({
    name: uniqueName("scanner"),
    type: hardware.scanType,
    config: {},
    internal: true,
  });
  await client.statuses.set(
    createTaskStatus({
      owner: task.resourceID(scanner.key),
      variant: "warning",
      message: "Failed to scan for devices",
      description,
      details: { running: true, rack: r.key, data },
    }),
  );
  return scanner;
};

/**
 * Creates a test device on the live Core and returns it. Without a rack, it creates one
 * for the device. Names are generated Core-safe unless overridden.
 */
export const createTestDevice = async (
  client: Synnax,
  {
    configured = true,
    name,
    rack: rackKey,
    location = "dev1",
    identifier,
    ...rest
  }: CreateTestDeviceOptions = {},
): Promise<ni.device.Device> => {
  rackKey ??= (await client.racks.create({ name: uniqueName("rack") })).key;
  return await client.ni.devices.create({
    name: name ?? uniqueName("device"),
    rack: rackKey,
    resourceName: id.create(),
    model: "model",
    alias: location,
    identifier: configured ? (identifier ?? id.create()) : undefined,
    ...rest,
  });
};

export const TEST_DEVICE_STATUS_MESSAGE = "Device reported";

/** Writes the status a Driver reports for a test device. */
export const setTestDeviceStatus = async (
  client: Synnax,
  { key, name, rack }: Pick<ni.device.Device, "key" | "name" | "rack">,
): Promise<void> => {
  await client.statuses.set(
    status.create<typeof ni.device.statusDetailsZ>({
      owner: ni.device.resourceID(key),
      name,
      variant: "success",
      message: TEST_DEVICE_STATUS_MESSAGE,
      details: { rack, device: key, connected: true },
    }),
  );
};

/** Builds the tree resource that the tree hands to device context-menu items. */
export const createDeviceResource = (
  dev: Pick<ni.device.Device, "key" | "name">,
): Tree.Resource => createResource(ni.device.resourceID(dev.key), dev.name);

export interface RenderMenuItemOptions {
  /** Client backing the Console wrapper; null (default) for Core-free specs. */
  client?: Synnax | null;
  /** Receives every event the item reports; discards them by default. */
  analytics?: Analytics.Sink;
}

export interface MenuItemHandle extends RenderResult {
  store: TestStore;
  /** The console wrapper backing the render, for seeding panel docs. */
  wrapper: FC<PropsWithChildren>;
  /** The window's modal store, for driving prompt dismissal from the spec. */
  modals: Session.Modals.Store;
}

const rackPath = deep.path<{ rack: number }>().rack;

/** Shows the rack of the device form, so a spec can wait for a select to set it. */
export const RackProbe = (): ReactElement => {
  const value = Form.useFieldValue(rackPath, { optional: true });
  return <div>{`rack:${value ?? "none"}`}</div>;
};
RackProbe.displayName = "RackProbe";

/**
 * Mounts a device change listener hook in the Console provider stack of the client, and
 * waits until its change stream is live. statuses returns the notifications the
 * listener has raised.
 */
export const renderListener = async (
  useListen: () => void,
  client: Synnax,
): Promise<{ statuses: () => Status.NotificationSpec[] }> => {
  const { wrapper } = await createConsoleWrapper({ client });
  const Listener = (): null => {
    useListen();
    return null;
  };
  let latest: Status.NotificationSpec[] = [];
  render(
    <>
      <Listener />
      <CaptureStatuses onStatuses={(s) => (latest = s)} />
    </>,
    { wrapper },
  );
  await waitForStreamLive(client.connection);
  return { statuses: () => latest };
};

/**
 * Renders a device context-menu item inside the full Console provider stack, a Pluto
 * menu, and a mounted modal stack, so items can open prompts and place layouts.
 */
export const renderMenuItem = async (
  node: ReactElement,
  { client = null, analytics = Analytics.NOOP }: RenderMenuItemOptions = {},
): Promise<MenuItemHandle> => {
  const { wrapper: Console, store } = await createConsoleWrapper({ client });
  const wrapper = wrapWithSink(Console, analytics);
  const captured: { modals?: Session.Modals.Store } = {};
  const ModalStoreProbe = (): null => {
    captured.modals = Session.Modals.useStore("renderMenuItem");
    return null;
  };
  ModalStoreProbe.displayName = "ModalStoreProbe";
  let rendered!: RenderResult;
  // An item can suspend on a device fetch, and a tree bounds its menus the same way.
  await act(async () => {
    rendered = render(
      <>
        <Errors.SuspenseBoundary loading={null}>
          <PMenu.Menu>{node}</PMenu.Menu>
        </Errors.SuspenseBoundary>
        <Modals.Stack />
        <ModalStoreProbe />
      </>,
      { wrapper },
    );
  });
  if (captured.modals == null) throw new Error("modal store was not captured");
  return { ...rendered, store, wrapper, modals: captured.modals };
};

const deviceFormSchema = z.object({
  config: z.object({ device: z.string(), channels: z.array(z.unknown()) }),
  rack: z.number().optional(),
});

interface DeviceFormFixtureProps extends PropsWithChildren {
  deviceKey: string;
  selectableKey?: string;
  channels?: unknown[];
  mode?: Form.Mode;
}

const DeviceFormFixture = ({
  deviceKey,
  selectableKey,
  channels = [],
  mode,
  children,
}: DeviceFormFixtureProps): ReactElement => {
  const methods = Form.use({
    schema: deviceFormSchema,
    values: { config: { device: deviceKey, channels } },
    mode,
  });
  return (
    <Form.Form<typeof deviceFormSchema> {...methods}>
      {children}
      {selectableKey != null && (
        <button onClick={() => methods.set(path.config.device, selectableKey)}>
          select device
        </button>
      )}
    </Form.Form>
  );
};
DeviceFormFixture.displayName = "DeviceFormFixture";

export interface RenderWithDeviceFormOptions extends Pick<
  RenderOptions,
  "onCaughtError"
> {
  deviceKey: string;
  /**
   * When set, the fixture renders a "select device" button that writes this key into
   * the form's config.device field, letting a spec flip the selection mid-test.
   */
  selectableKey?: string;
  /** The form's config.channels. Defaults to none. */
  channels?: unknown[];
  /** Renders the form read-only with "preview". Defaults to "normal". */
  mode?: Form.Mode;
  client?: Synnax | null;
}

/**
 * Renders ui inside the Console provider stack and a Form context shaped like a task
 * config: config.device holds the selected device key, and config.channels holds the
 * channels.
 */
export const renderWithDeviceForm = async (
  ui: ReactElement,
  {
    deviceKey,
    selectableKey,
    channels,
    mode,
    client = null,
    onCaughtError,
  }: RenderWithDeviceFormOptions,
): Promise<RenderResult & { store: TestStore }> => {
  const { wrapper, store } = await createConsoleWrapper({ client });
  const rendered = await renderSuspended(
    <DeviceFormFixture
      deviceKey={deviceKey}
      selectableKey={selectableKey}
      channels={channels}
      mode={mode}
    >
      {ui}
    </DeviceFormFixture>,
    { wrapper, onCaughtError },
  );
  return { ...rendered, store };
};

/**
 * Renders a device select in a device form with no device, next to a RackProbe.
 * @param options - The device form options. deviceKey defaults to none.
 */
export const renderSelectInForm = async (
  props: SelectProps,
  options: Omit<RenderWithDeviceFormOptions, "deviceKey">,
): Promise<RenderResult & { store: TestStore }> =>
  await renderWithDeviceForm(
    <>
      <Select {...props} />
      <RackProbe />
    </>,
    { deviceKey: "", ...options },
  );

/**
 * Shared test suite that verifies a device propertiesZ schema is tolerant of missing /
 * incomplete data — the core requirement for backward-compatible device retrieval.
 * @param name - human-readable integration name shown in test output.
 * @param schema - the Zod schema under test (e.g. `propertiesZ`).
 * @param zeroProperties - the ZERO_PROPERTIES constant for the integration.
 * @param partialCases - optional extra cases: each entry is `[label, input]` where
 * `input` is a partial properties object that the schema must accept.
 */
interface TestPropertiesSchemaOptions {
  /** Set to false to skip the empty `{}` parse test (e.g., for versioned schemas). */
  testEmpty?: boolean;
}

export const testPropertiesSchema = (
  name: string,
  schema: z.ZodType,
  zeroProperties: unknown,
  partialCases: Array<[string, unknown]> = [],
  options: TestPropertiesSchemaOptions = {},
): void => {
  const { testEmpty = true } = options;
  describe(`${name} propertiesZ`, () => {
    it("should parse ZERO_PROPERTIES", () => {
      expect(schema.validate(zeroProperties)).toBe(true);
    });

    if (testEmpty)
      it("should parse completely empty properties", () => {
        expect(schema.validate({})).toBe(true);
      });

    if (testEmpty)
      it("should produce independent objects for successive parses of empty input", () => {
        const a = schema.parse({});
        const b = schema.parse({});
        expect(a).toEqual(b);
        expect(a).not.toBe(b);
        // Mutate a nested object/array in `a` and verify `b` is unaffected.
        const aAny = a as Record<string, unknown>;
        for (const key of Object.keys(aAny)) {
          const val = aAny[key];
          if (narrow.isObject(val)) {
            val.__test = true;
            expect((b as Record<string, unknown>)[key]).not.toHaveProperty("__test");
            delete val.__test;
            break;
          }
          if (Array.isArray(val)) {
            val.push("__test");
            expect((b as Record<string, unknown>)[key]).not.toContain("__test");
            val.pop();
            break;
          }
        }
      });

    for (const [label, input] of partialCases)
      it(`should parse ${label}`, () => {
        expect(schema.validate(input)).toBe(true);
      });
  });
};
