// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { Size, TimeSpan, TimeStamp } from "@synnaxlabs/x";

import { Core } from "@/core";
import type { Bridge } from "@/native/bridge";

const ago = (span: TimeSpan): TimeStamp => TimeStamp.now().sub(span);

const AUTHORITY: installation.Authority = {
  certificate: "-----BEGIN CERTIFICATE-----\n-----END CERTIFICATE-----\n",
  fingerprint: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
  starts: ago(TimeSpan.days(30)),
  expires: TimeStamp.now().add(TimeSpan.days(20 * 365)),
};

/** What a Core reports that every network can reach without encryption. */
export const PRETEND_SETTINGS: installation.Settings = {
  listener: { port: 9090, networks: "all", encrypted: false },
  driver: true,
  verbose: false,
};

/** The networks of the pretend computer. */
export const PRETEND_NETWORKS: Core.Network[] = [
  { name: "Ethernet", address: "192.168.1.20", network: "192.168.1.0/24" },
  { name: "Wi-Fi", address: "10.0.4.17", network: "10.0.4.0/22" },
];

export const PRETEND_DISK: installation.Disk = {
  telemetry: Size.gigabytes(48),
  free: Size.gigabytes(212),
  size: Size.gigabytes(500),
  reserve: Size.gigabytes(1),
};

/** What a new Core reports, which encrypts and serves only its own computer. */
export const PRETEND_ENCRYPTED: Partial<installation.State> = {
  settings: {
    ...PRETEND_SETTINGS,
    listener: { port: 9090, networks: "none", encrypted: true },
  },
  addresses: [
    {
      host: "localhost",
      port: 9090,
      secure: true,
      loopback: true,
      plainLoopback: true,
    },
  ],
  ca: AUTHORITY,
};

/** What an encrypted Core reports that lets other computers connect. */
export const PRETEND_SHARED: Partial<installation.State> = {
  settings: {
    ...PRETEND_SETTINGS,
    listener: { port: 9090, networks: "all", encrypted: true },
  },
  addresses: [
    {
      host: "localhost",
      networkHost: "test-cell-2",
      port: 9090,
      secure: true,
      loopback: false,
      plainLoopback: true,
    },
  ],
  ca: AUTHORITY,
};

/** Like PRETEND_SHARED, with a certificate that ends soon. */
const PRETEND_EXPIRING: Partial<installation.State> = {
  ...PRETEND_SHARED,
  ca: { ...AUTHORITY, expires: TimeStamp.now().add(TimeSpan.days(41)) },
};

/** Like PRETEND_SHARED, on a computer with a clock that is behind. */
export const PRETEND_FUTURE: Partial<installation.State> = {
  ...PRETEND_SHARED,
  ca: { ...AUTHORITY, starts: TimeStamp.now().add(TimeSpan.days(1)) },
};

const RECORDINGS: installation.Activity[] = [
  {
    type: "task",
    name: "Tank pressures",
    started: ago(TimeSpan.minutes(102)),
    autoStart: true,
  },
  {
    type: "task",
    name: "Load cells",
    started: ago(TimeSpan.minutes(102)),
    autoStart: false,
  },
  { type: "writer", name: "Valve control", started: ago(TimeSpan.seconds(751)) },
];

const PORT_IN_USE: installation.State["cause"] = {
  type: "port_in_use",
  message: "listen tcp :9090: bind: address already in use",
  port: 9090,
  program: "nginx",
};

// Where the state of each condition differs from the state of a Core that records.
const STATES: Record<Core.Condition, Partial<installation.State>> = {
  running: {},
  starting: { phase: "starting", step: "services", addresses: [], activities: [] },
  stopping: { phase: "stopping", activities: [] },
  updating: { phase: "stopped", addresses: [], activities: [] },
  moving: { phase: "stopped", addresses: [], activities: [] },
  held: { phase: "stopped", addresses: [], activities: [] },
  stopped: { phase: "stopped", addresses: [], activities: [] },
  crashed: { activities: [], updated: ago(TimeSpan.minutes(18)) },
  failed: {
    phase: "failed",
    step: "port",
    addresses: [],
    activities: [],
    cause: PORT_IN_USE,
  },
  unknown: {},
};

export interface PretendOptions {
  /** What differs from the state that the condition usually has. */
  state?: Partial<installation.State>;
  /** What differs from the rest of the snapshot. */
  snapshot?: Partial<Omit<Core.Snapshot, "state" | "condition">>;
}

/** The home folder of the pretend person. */
export const PRETEND_HOME = "/Users/ana";

/** @returns an update from 0.63.0 to 0.64.0, changed by overrides. */
export const pretendUpdate = (
  overrides: Partial<installation.Update> = {},
): installation.Update => ({
  from: "0.63.0",
  to: "0.64.0",
  phase: "running",
  step: "install",
  whenIdle: false,
  undo: false,
  refused: false,
  process: 512,
  started: ago(TimeSpan.seconds(40)),
  updated: TimeStamp.now(),
  ...overrides,
});

const DATA = "/Library/Application Support/synnax-core/data";

/** @returns a move of the data to another disk, changed by overrides. */
export const pretendMove = (
  overrides: Partial<installation.Move> = {},
): installation.Move => ({
  older: false,
  from: DATA,
  to: "/Volumes/Data/Synnax Core",
  phase: "copying",
  copied: Size.gigabytes(12),
  total: Size.gigabytes(48),
  process: 512,
  started: ago(TimeSpan.minutes(3)),
  updated: TimeStamp.now(),
  ...overrides,
});

/** @returns a copy of the data of an older Core, changed by overrides. */
export const pretendCopy = (
  overrides: Partial<installation.Move> = {},
): installation.Move =>
  pretendMove({
    from: `${PRETEND_HOME}/Desktop/synnax-data`,
    to: "/Library/Application Support/synnax-core/data-2",
    older: true,
    ...overrides,
  });

/** @returns the data of an older Core that runs, changed by overrides. */
export const pretendOlder = (
  overrides: Partial<installation.OlderData> = {},
): installation.OlderData => ({
  path: `${PRETEND_HOME}/Desktop/synnax-data`,
  size: Size.gigabytes(48),
  written: TimeStamp.now(),
  running: true,
  process: 3141,
  listen: "0.0.0.0:9090",
  ...overrides,
});

/** The undo of an update to the version of the pretend Core. */
export const PRETEND_GO_BACK: installation.GoBack = {
  version: "0.62.1",
  created: ago(TimeSpan.hours(27)),
  losesTelemetry: false,
  removesTool: false,
};

/** @returns what the tool knows about a Core in the given condition. */
export const pretendSnapshot = (
  condition: Core.Condition = "running",
  { state, snapshot }: PretendOptions = {},
): Core.Snapshot => ({
  condition,
  iconHidden: false,
  fileVault: false,
  hold:
    condition === "held"
      ? { user: "ana", created: ago(TimeSpan.minutes(47)), startType: "automatic" }
      : undefined,
  update: condition === "updating" ? pretendUpdate() : undefined,
  move:
    condition === "moving"
      ? pretendMove({ phase: "switching", copied: Size.gigabytes(48) })
      : undefined,
  state: {
    version: "0.63.0",
    phase: "running",
    step: "serve",
    process: 412,
    started: ago(TimeSpan.hours(27)),
    updated: TimeStamp.now(),
    addresses: [
      {
        host: "localhost",
        networkHost: "test-cell-2",
        port: 9090,
        secure: false,
        loopback: false,
        plainLoopback: false,
      },
    ],
    activities: RECORDINGS,
    diskFull: false,
    consoleUpdates: false,
    data: DATA,
    settings: PRETEND_SETTINGS,
    disk: PRETEND_DISK,
    ...STATES[condition],
    ...state,
  },
  ...snapshot,
});

/** @returns a native side that always shows the snapshot, changed by overrides. */
export const pretend = (
  snapshot: Core.Snapshot,
  overrides: Partial<Bridge> = {},
): Bridge => ({
  platform: "macos",
  watchCore: (onChange) => {
    onChange(snapshot);
    return () => {};
  },
  watchQuestion: () => () => {},
  change: () => {},
  check: () => {},
  checkRelease: () => {},
  chooseFile: () => {},
  chooseFolder: () => {},
  findData: async () => [],
  chooseData: async () => null,
  readHome: async () => PRETEND_HOME,
  dismissUpdate: () => {},
  dismissMove: () => {},
  saveCertificate: () => {},
  readNetworks: async () => PRETEND_NETWORKS,
  showData: () => {},
  showOldData: () => {},
  showSettings: () => {},
  openConsole: () => {},
  openWindow: () => {},
  closePanel: () => {},
  resizePanel: () => {},
  showIcon: () => {},
  hideIcon: () => {},
  ...overrides,
});

/** What a Core reports that nobody has used yet. */
export const PRETEND_NEW: Partial<installation.State> = {
  ...PRETEND_ENCRYPTED,
  started: ago(TimeSpan.seconds(20)),
  activities: [],
  setup: { username: "synnax", shared: false },
  disk: { ...PRETEND_DISK, telemetry: Size.megabytes(2), free: Size.gigabytes(260) },
};

const LONG_ERROR =
  "failed to open the engine: open /Library/Application Support/synnax-core/data/kv/000123.sst: too many open files: raise the limit of open files for the service, then start the Core again";

const CONFIG_ERROR =
  'failed to read the config: listeners.0.port: "909O" is not a number';

const SCENES: Record<string, () => Core.Snapshot> = {
  idle: () => pretendSnapshot("running", { state: { activities: [] } }),
  busy: () =>
    pretendSnapshot("running", {
      state: {
        activities: Array.from({ length: 24 }, (_, i) => ({
          type: "task",
          name: `Thermocouple rack ${i + 1}`,
          started: ago(TimeSpan.minutes(i + 1)),
          autoStart: i % 3 !== 0,
        })),
      },
    }),
  encrypted: () =>
    pretendSnapshot("running", { state: { ...PRETEND_ENCRYPTED, activities: [] } }),
  console_updates: () =>
    pretendSnapshot("running", {
      state: { ...PRETEND_SHARED, activities: [], consoleUpdates: true },
    }),
  console_updates_plain: () =>
    pretendSnapshot("running", { state: { activities: [], consoleUpdates: true } }),
  shared: () =>
    pretendSnapshot("running", { state: { ...PRETEND_SHARED, activities: [] } }),
  shared_busy: () => pretendSnapshot("running", { state: PRETEND_SHARED }),
  firewall_closed: () =>
    pretendSnapshot("running", {
      state: { ...PRETEND_SHARED, activities: [] },
      snapshot: { firewallOpen: false },
    }),
  certificate_ends: () =>
    pretendSnapshot("running", { state: { ...PRETEND_EXPIRING, activities: [] } }),
  clock_behind: () =>
    pretendSnapshot("running", { state: { ...PRETEND_FUTURE, activities: [] } }),
  config_invalid: () =>
    pretendSnapshot("failed", {
      state: {
        step: "config",
        settings: undefined,
        disk: undefined,
        cause: { type: "config_invalid", message: CONFIG_ERROR },
      },
    }),
  many_networks: () =>
    pretendSnapshot("running", {
      state: { settings: { driver: true, verbose: false }, activities: [] },
    }),
  disk_full: () =>
    pretendSnapshot("running", {
      state: {
        diskFull: true,
        disk: { ...PRETEND_DISK, free: Size.megabytes(900) },
      },
    }),
  other: () =>
    pretendSnapshot("failed", {
      state: { step: "data", cause: { type: "other", message: LONG_ERROR } },
    }),
  setup: () =>
    pretendSnapshot("running", {
      state: {
        started: ago(TimeSpan.seconds(20)),
        activities: [],
        setup: { username: "synnax", shared: false },
      },
    }),
  setup_failed: () =>
    pretendSnapshot("running", {
      state: { activities: [], setup: { username: "synnax", shared: false } },
      snapshot: {
        request: {
          change: { type: "setup" },
          error: "Choose a password that is not the old one.",
        },
      },
    }),
  setup_disk_full: () =>
    pretendSnapshot("running", {
      state: {
        activities: [],
        diskFull: true,
        setup: { username: "synnax", shared: false },
      },
    }),
  no_details: () => ({ ...pretendSnapshot(), state: undefined }),
  waiting: () =>
    pretendSnapshot("held", { snapshot: { request: { change: { type: "start" } } } }),
  declined: () =>
    pretendSnapshot("running", {
      snapshot: {
        request: {
          change: { type: "stop" },
          error: "the service did not stop in time",
        },
        iconHidden: true,
        fileVault: true,
      },
    }),
  update: () => pretendSnapshot("running", { snapshot: { latest: "0.64.0" } }),
  update_idle: () =>
    pretendSnapshot("running", {
      state: { activities: [] },
      snapshot: { latest: "0.64.0", file: "synnax-core-v0.64.0-macos" },
    }),
  update_downloading: () =>
    pretendSnapshot("running", {
      snapshot: {
        latest: "0.64.0",
        update: pretendUpdate({ step: "download", whenIdle: true }),
      },
    }),
  update_waiting: () =>
    pretendSnapshot("running", {
      snapshot: {
        latest: "0.64.0",
        update: pretendUpdate({ phase: "waiting", step: "download", whenIdle: true }),
      },
    }),
  update_restoring: () =>
    pretendSnapshot("updating", {
      snapshot: { update: pretendUpdate({ step: "restore" }) },
    }),
  update_failed: () =>
    pretendSnapshot("running", {
      snapshot: {
        latest: "0.64.0",
        update: pretendUpdate({
          phase: "failed",
          step: "restore",
          error:
            "the new Core did not start: failed to open the engine: too many open files",
        }),
      },
    }),
  update_refused: () =>
    pretendSnapshot("running", {
      snapshot: {
        latest: "0.64.0",
        refused: "0.64.0",
        update: pretendUpdate({
          phase: "failed",
          step: "restore",
          refused: true,
          error:
            "Core 0.63.0 runs again. Cause: the Core did not start: the license does not cover this version",
        }),
      },
    }),
  update_dismissed: () =>
    pretendSnapshot("running", { snapshot: { latest: "0.64.0", refused: "0.64.0" } }),
  update_checked: () => pretendSnapshot("running", { snapshot: { check: "done" } }),
  update_unknown: () => pretendSnapshot("running", { snapshot: { check: "failed" } }),
  go_back: () => pretendSnapshot("running", { state: { goBack: PRETEND_GO_BACK } }),
  go_back_costly: () =>
    pretendSnapshot("running", {
      state: {
        goBack: { ...PRETEND_GO_BACK, losesTelemetry: true, removesTool: true },
      },
    }),
  data_missing: () =>
    pretendSnapshot("failed", {
      state: {
        step: "data",
        disk: undefined,
        cause: {
          type: "data_missing",
          message: `the data folder ${DATA} is not there`,
        },
      },
    }),
  move: () =>
    pretendSnapshot("running", { snapshot: { folder: "/Volumes/Data/Synnax Core" } }),
  move_idle: () =>
    pretendSnapshot("running", {
      state: { activities: [] },
      snapshot: { folder: "/Volumes/Data/Synnax Core" },
    }),
  move_copying: () => pretendSnapshot("running", { snapshot: { move: pretendMove() } }),
  move_done: () =>
    pretendSnapshot("running", {
      state: { data: "/Volumes/Data/Synnax Core" },
      snapshot: { move: pretendMove({ phase: "done", copied: Size.gigabytes(48) }) },
    }),
  move_failed: () =>
    pretendSnapshot("running", {
      snapshot: {
        move: pretendMove({
          phase: "failed",
          error:
            "write /Volumes/Data/Synnax Core/cesium/1048580/0.domain: input/output error",
        }),
      },
    }),
  older: () => pretendSnapshot("running", { state: PRETEND_NEW }),
  older_blocked: () =>
    pretendSnapshot("failed", {
      state: {
        ...PRETEND_NEW,
        cause: { type: "port_in_use", message: "raw", port: 9090, program: "synnax" },
      },
    }),
  older_small_disk: () =>
    pretendSnapshot("running", {
      state: { ...PRETEND_NEW, disk: { ...PRETEND_DISK, free: Size.gigabytes(31) } },
    }),
  older_refused: () =>
    pretendSnapshot("running", {
      state: PRETEND_NEW,
      snapshot: {
        request: {
          change: {
            type: "use_data",
            path: `${PRETEND_HOME}/Desktop/synnax-data`,
            stop: true,
          },
          error: "a Core of the user maria works with the data. Stop it there first",
        },
      },
    }),
  older_copying: () =>
    pretendSnapshot("running", {
      state: PRETEND_NEW,
      snapshot: { move: pretendCopy() },
    }),
  older_copying_later: () =>
    pretendSnapshot("running", { snapshot: { move: pretendCopy() } }),
  older_switching: () =>
    pretendSnapshot("moving", {
      state: PRETEND_NEW,
      snapshot: { move: pretendCopy({ phase: "switching" }) },
    }),
  older_failed: () =>
    pretendSnapshot("running", {
      state: PRETEND_NEW,
      snapshot: {
        move: pretendCopy({
          phase: "failed",
          error: "version 0.25 wrote the data, which is too old for this Core",
        }),
      },
    }),
  older_done: () =>
    pretendSnapshot("running", {
      state: { ...PRETEND_SHARED, activities: [] },
      snapshot: { move: pretendCopy({ phase: "done" }) },
    }),
  older_done_local: () =>
    pretendSnapshot("running", {
      state: { ...PRETEND_ENCRYPTED, activities: [] },
      snapshot: { move: pretendCopy({ phase: "done" }) },
    }),
  older_password: () =>
    pretendSnapshot("running", {
      state: {
        ...PRETEND_SHARED,
        activities: [],
        setup: { username: "synnax", shared: true },
      },
      snapshot: { move: pretendCopy({ phase: "done" }) },
    }),
  older_password_local: () =>
    pretendSnapshot("running", {
      state: { ...PRETEND_NEW, setup: { username: "synnax", shared: true } },
      snapshot: { move: pretendCopy({ phase: "done" }) },
    }),
  move_refused: () =>
    pretendSnapshot("running", {
      snapshot: {
        request: {
          change: { type: "move" },
          error:
            "other accounts can move the folder /Volumes/Data. Choose a folder that only administrators can change",
        },
      },
    }),
  going_back: () =>
    pretendSnapshot("updating", {
      snapshot: { update: pretendUpdate({ to: "0.62.1", undo: true }) },
    }),
};

/** @returns the snapshot with the paths and the names of programs that Windows has. */
const toWindowsPath = (path: string): string => `C:${path.replaceAll("/", "\\")}`;

const toWindows = ({ state, move, ...other }: Core.Snapshot): Core.Snapshot => {
  const from = "C:\\ProgramData\\Synnax\\data";
  const to = "D:\\Synnax Core";
  const rest: Core.Snapshot = {
    ...other,
    ...(other.folder != null && { folder: to }),
    ...(move != null && {
      move: {
        ...move,
        ...(Core.isOlder(move)
          ? { from: toWindowsPath(move.from), to: `${from}-2` }
          : { from, to }),
      },
    }),
  };
  if (state == null) return rest;
  const cause =
    state.cause?.type === "port_in_use"
      ? { ...state.cause, program: "nginx.exe" }
      : state.cause;
  const data = state.data === DATA ? from : to;
  return { ...rest, state: { ...state, data, cause } };
};

const LONG_PATH = `${PRETEND_HOME}/Documents/Projects/2024/hot-fire-campaign/telemetry/stand-2/synnax-data`;

// What the search for the data of older Cores finds, by the name in the address.
const SEARCHES: Record<string, () => Promise<installation.OlderData[]>> = {
  one: async () => [pretendOlder()],
  stopped: async () => [pretendOlder({ running: false, written: ago(TimeSpan.DAY) })],
  unknown: async () => [
    pretendOlder({
      running: false,
      size: undefined,
      listen: undefined,
      written: ago(TimeSpan.days(40)),
    }),
  ],
  several: async () => [
    pretendOlder(),
    pretendOlder({
      path: LONG_PATH,
      size: Size.gigabytes(212),
      written: ago(TimeSpan.days(9)),
      running: false,
      listen: undefined,
    }),
    pretendOlder({
      path: `${PRETEND_HOME}/synnax-data`,
      size: Size.megabytes(640),
      written: ago(TimeSpan.days(420)),
      running: false,
      listen: undefined,
    }),
  ],
  many: async () =>
    Array.from({ length: 9 }, (_, i) =>
      pretendOlder({
        path: `${PRETEND_HOME}/stands/stand-${i + 1}/synnax-data`,
        written: ago(TimeSpan.days(i)),
        running: i === 0,
      }),
    ),
  slow: async () => await new Promise(() => {}),
  fails: async () => await Promise.reject(new Error("the search did not start")),
};

/**
 * @returns the native side of a page in a browser, which has no Core. The address picks
 * what to show: `scene` or `condition`, `question`, `platform`, `fileVault`, and in
 * `older` what the search for older data finds.
 */
export const pretendPage = (params: URLSearchParams): Bridge => {
  const scene = SCENES[params.get("scene") ?? ""];
  const { data: condition } = Core.conditionZ.safeParse(params.get("condition"));
  const { data: question } = Core.questionZ.safeParse(params.get("question"));
  const snapshot = {
    ...(scene?.() ?? pretendSnapshot(condition)),
    ...(params.has("fileVault") && { fileVault: true }),
  };
  const windows = params.get("platform") === "windows";
  const search = SEARCHES[params.get("older") ?? ""] ?? (async () => []);
  const findData = async (): Promise<installation.OlderData[]> => {
    const found = await search();
    if (!windows) return found;
    return found.map((data) => ({ ...data, path: toWindowsPath(data.path) }));
  };
  return pretend(windows ? toWindows(snapshot) : snapshot, {
    platform: windows ? "windows" : "macos",
    findData,
    chooseData: async () =>
      pretendOlder({
        path: windows ? "E:\\Archive\\synnax-data" : "/Volumes/Archive/synnax-data",
        running: false,
      }),
    watchQuestion: (onAsk) => {
      if (question != null) onAsk(question);
      return () => {};
    },
  });
};
