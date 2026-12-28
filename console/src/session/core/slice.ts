// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createSlice, type PayloadAction } from "@reduxjs/toolkit";
import { synnaxParamsZ } from "@synnaxlabs/client";
import { array, compare, uuid } from "@synnaxlabs/x";
import * as z from "zod";

// Picked rather than omitted: the client's params carry behavioral fields a session
// has no business storing, and a new one must not reach the disk by default.
export const coreZ = synnaxParamsZ.pick({ host: true }).extend({
  insecure: z.boolean(),
  /**
   * Whether the Console reaches the Core through its CNSA 2.0 proxy, which offers only
   * ML-KEM-1024 and AES-256-GCM. Records from older releases have none.
   */
  cnsa2: z.boolean().default(false),
  /**
   * The SHA-256, in hexadecimal, of the CA certificate that a person accepted for the
   * Core after they compared its code. The Console then connects through its TLS proxy,
   * which trusts that CA alone. Absent for a Core that the operating system trusts, and
   * for a CNSA 2.0 Core. A Console before 0.63 drops it, and the next one asks again.
   */
  ca: z.string().optional(),
  // A record holds no credentials until its first login, so the stored shape
  // accepts them empty where the login form does not.
  username: z.string(),
  password: z.string(),
  /**
   * An OpenID Connect code the person has just logged in with. It works once, so it
   * never reaches the disk; the session it opens resumes from its token or cookie.
   */
  oidc: synnaxParamsZ.shape.oidc,
  /**
   * The token of a session a browser redeemed for a Core that does not serve the page,
   * so no cookie can hold it. It never reaches the disk.
   */
  token: synnaxParamsZ.shape.token,
  /**
   * When a person last logged in to the Core on this machine. Each window connects
   * again, and on desktop reads the keychain again, when it changes.
   */
  lastLogin: z.number().optional(),
  /**
   * When a window last saved a session token for the Core. A window whose session
   * ended reads the saved token again when it changes.
   */
  lastTokenSave: z.number().optional(),
  key: z.string(),
  name: z.string().min(1, { error: "Name is required" }),
  // Coerced because the connect form's port field yields a string. One type reaches
  // the store, so records built by hand and by the form compare equal.
  port: z.coerce.number({ error: "Port is required" }).int().positive(),
  /**
   * The cluster the Core last connected to. Cached so a session opens the cluster's
   * stored state before a connection is up; absent until the first connection.
   */
  clusterKey: z.string().optional(),
  /**
   * The display name of the user whose session last opened on the Core. A logout
   * clears it.
   */
  user: z.string().optional(),
});
export interface Core extends z.infer<typeof coreZ> {}

// Records saved before 0.63 hold secure, and a record with neither never used TLS.
// Releases before 0.61 saved the password, which no longer logs in.
const fromStored = (raw: unknown): unknown => {
  if (typeof raw !== "object" || raw === null) return raw;
  const secure = "secure" in raw && raw.secure === true;
  return { insecure: !secure, ...raw, password: "" };
};

/** A {@link Core} as the store holds it, which may come from an older release. */
export const storedCoreZ = z.preprocess(fromStored, coreZ);

/** The local Core a desktop session starts with. */
const LOCAL_KEY = "LOCAL";

/**
 * The Core serving a browser Console. Stored state is scoped to the page's origin and a
 * served Console's address is that origin, so a session sees one served Core.
 */
export const SERVED_KEY = "SERVED";

/**
 * The Core that Synnax Desktop bundles and runs. Desktop supplies its address on each
 * launch and its password never enters the store.
 */
export const EMBEDDED_KEY = "EMBEDDED";

const LOCAL: Core = {
  key: LOCAL_KEY,
  name: "Central",
  host: "localhost",
  port: 9571,
  username: "synnax",
  password: "seldon",
  insecure: true,
  cnsa2: false,
};

// Releases through 0.61 shipped a default Core for a public demo deployment that no
// longer exists. A user who repointed that record at their own Core keeps it.
const RETIRED_DEMO_KEY = "DEMO";
const RETIRED_DEMO_HOST = "demo.synnaxlabs.com";

export const sliceStateZ = z
  .object({
    version: z.literal(0).default(0),
    selected: z.string().optional(),
    cores: z.record(z.string(), storedCoreZ).default({ [LOCAL_KEY]: LOCAL }),
    /** The key of every Core in the order the list shows them. */
    order: z.string().array().default([]),
  })
  .transform((state) => {
    const { [RETIRED_DEMO_KEY]: demo, ...rest } = state.cores;
    const retired = demo?.host === RETIRED_DEMO_HOST;
    const cores = retired ? rest : state.cores;
    const selected =
      retired && state.selected === RETIRED_DEMO_KEY ? undefined : state.selected;
    // Releases through 0.62 stored no order and an older Console drops this one, so a
    // Core missing from it joins at the end, in name order.
    const kept = state.order.filter((key) => key in cores);
    const missing = Object.values(cores)
      .filter(({ key }) => !kept.includes(key))
      .sort(compare.by(({ name }) => name))
      .map(({ key }) => key);
    return { ...state, selected, cores, order: [...kept, ...missing] };
  });

export interface SliceState extends z.infer<typeof sliceStateZ> {}

export const ZERO_SLICE_STATE = sliceStateZ.parse({});

export const SLICE_NAME = "core";

export interface StoreState {
  [SLICE_NAME]: SliceState;
}

export interface SetPayload extends Omit<
  Core,
  "key" | "clusterKey" | "user" | "cnsa2"
> {
  /** The key to store under. A Core the user has just added gets a generated one. */
  key?: string;
  cnsa2?: boolean;
}

export type SelectPayload = string;

export type RemovePayload = string | string[];

export interface RenamePayload {
  key: string;
  name: string;
}

export interface ReorderPayload {
  key: string;
  /** The place in the order that the Core takes. */
  index: number;
}

/** Accepts the CA certificate of a Core, which the Console then reaches over TLS. */
export interface AcceptCertificatePayload {
  key: string;
  /** The SHA-256 of the CA certificate that the person accepted, in hexadecimal. */
  ca: string;
}

export interface SetUserPayload {
  key: string;
  /** The display name, or undefined to clear it. */
  user?: string;
}

export interface RecordLoginPayload {
  key: string;
  /** When the login finished, in milliseconds since the Unix epoch. */
  at: number;
}

export interface RecordTokenSavePayload {
  key: string;
  /** When the save finished, in milliseconds since the Unix epoch. */
  at: number;
}

export interface SetClusterKeyPayload {
  key: string;
  clusterKey: string;
}

const { actions, reducer } = createSlice({
  name: SLICE_NAME,
  initialState: ZERO_SLICE_STATE,
  reducers: {
    set: {
      prepare: ({ key, cnsa2 = false, ...core }: SetPayload) => ({
        payload: { ...core, cnsa2, key: key ?? uuid.create() },
      }),
      reducer: (state, { payload }: PayloadAction<Core>) => {
        // The cached cluster and user are the last ones this record reached, not a
        // claim about where its current address points. A repointed record keeps them
        // until a connection answers for the new address, so nothing drops that
        // cluster's stored state on a guess.
        const prev = state.cores[payload.key];
        if (prev == null) state.order.push(payload.key);
        state.cores[payload.key] = {
          ...payload,
          clusterKey: prev?.clusterKey,
          user: prev?.user,
        };
      },
    },
    remove: (state, { payload: keys }: PayloadAction<RemovePayload>) => {
      const removed = array.toArray(keys);
      removed.forEach((key) => delete state.cores[key]);
      state.order = state.order.filter((key) => !removed.includes(key));
      if (state.selected != null && removed.includes(state.selected))
        state.selected = undefined;
    },
    select: (state, { payload: key }: PayloadAction<SelectPayload>) => {
      state.selected = key;
    },
    clearSelected: (state) => {
      state.selected = undefined;
    },
    rename: (state, { payload: { key, name } }: PayloadAction<RenamePayload>) => {
      const core = state.cores[key];
      if (core != null) core.name = name;
    },
    reorder: (state, { payload: { key, index } }: PayloadAction<ReorderPayload>) => {
      const from = state.order.indexOf(key);
      if (from === -1) return;
      state.order.splice(from, 1);
      state.order.splice(index, 0, key);
    },
    // a removed Core stays removed; the record keeps any edit made during the login
    recordLogin: (
      state,
      { payload: { key, at } }: PayloadAction<RecordLoginPayload>,
    ) => {
      const core = state.cores[key];
      if (core == null) return;
      core.username = "";
      core.password = "";
      core.oidc = undefined;
      core.lastLogin = at;
      state.selected = key;
    },
    recordTokenSave: (
      state,
      { payload: { key, at } }: PayloadAction<RecordTokenSavePayload>,
    ) => {
      const core = state.cores[key];
      if (core != null) core.lastTokenSave = at;
    },
    acceptCertificate: (
      state,
      { payload: { key, ca } }: PayloadAction<AcceptCertificatePayload>,
    ) => {
      const core = state.cores[key];
      if (core == null) return;
      core.ca = ca;
      core.insecure = false;
    },
    setUser: (state, { payload: { key, user } }: PayloadAction<SetUserPayload>) => {
      const core = state.cores[key];
      if (core != null) core.user = user;
    },
    setClusterKey: (
      state,
      { payload: { key, clusterKey } }: PayloadAction<SetClusterKeyPayload>,
    ) => {
      const core = state.cores[key];
      if (core != null) core.clusterKey = clusterKey;
    },
  },
});

export const {
  acceptCertificate,
  set,
  select,
  clearSelected,
  remove,
  rename,
  reorder,
  recordLogin,
  recordTokenSave,
  setClusterKey,
  setUser,
} = actions;

const purgeSecrets = <S extends StoreState>(state: S): S => ({
  ...state,
  [SLICE_NAME]: {
    ...state[SLICE_NAME],
    cores: Object.fromEntries(
      Object.entries(state[SLICE_NAME].cores).map(
        ([key, { oidc: _, token: __, ...core }]) => [key, { ...core, password: "" }],
      ),
    ),
  },
});

// A 0.62 Console reads secure, so it keeps TLS after a downgrade. Drop with 0.62.
const writeSecure = <S extends StoreState>(state: S): S => ({
  ...state,
  [SLICE_NAME]: {
    ...state[SLICE_NAME],
    cores: Object.fromEntries(
      Object.entries(state[SLICE_NAME].cores).map(([key, core]) => [
        key,
        { ...core, secure: !core.insecure },
      ]),
    ),
  },
});

/**
 * Keeps every password, OpenID Connect code, and redeemed session token out of the
 * stored state; a session resumes from its keychain token or cookie. Writes secure next
 * to insecure for older releases.
 */
export const PERSIST_EXCLUDE = [purgeSecrets, writeSecure];

export { reducer };

export type Action = ReturnType<(typeof actions)[keyof typeof actions]>;
