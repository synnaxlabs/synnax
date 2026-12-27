// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Provider } from "@synnaxlabs/drift/react";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Status } from "@synnaxlabs/lyra/status";
import {
  Color,
  Control,
  Staleness,
  Status as PStatus,
  Synnax,
  Telem,
} from "@synnaxlabs/pluto";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useEffect,
  useState,
} from "react";

import { Access } from "@/platform/access";
import { Core } from "@/platform/core";
import { Linked } from "@/platform/linked";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

interface ScopeProps extends PropsWithChildren {
  core: Session.Linked.Core;
}

/**
 * Gives its children everything that belongs to one Core: a session, a client, live
 * telemetry, staleness, colors, and a stack of modals. The Core that the person logged
 * in to already has all of it around the window, so its scope adds only the name.
 */
export const Scope = ({ core, children }: ScopeProps): ReactElement => (
  <Session.Linked.CoreContext value={core.key}>
    <Haul.Scope name={core.key}>
      <Status.AdderScope change={nameStatus(core.key)}>
        <PStatus.WorkerBridge>
          {Session.Linked.isHome(core.key) ? (
            <Published>{children}</Published>
          ) : (
            <OtherScope core={core}>
              <Published>{children}</Published>
            </OtherScope>
          )}
        </PStatus.WorkerBridge>
      </Status.AdderScope>
    </Haul.Scope>
  </Session.Linked.CoreContext>
);

// Both Cores add statuses with the same keys, such as the one of their connection.
const nameStatus =
  (core: string) =>
  (spec: Status.Crude): Status.Crude => {
    const on = Session.Linked.nameOf(core);
    const { key, name } = spec;
    let named = `${name} on ${on}`;
    if (name == null || name === "") named = on;
    else if (name === "Connection" || name === on) named = `Link to ${on}`;
    if (key == null) return { ...spec, name: named };
    // The Core is at the end of the key, because notifications find the kind of a
    // status by its prefix.
    return { ...spec, name: named, key: Session.Linked.statusKey(core, key) };
  };

const Published = ({ children }: PropsWithChildren): ReactElement => {
  const key = Session.Linked.useKey();
  const { variant, key: status } = Synnax.useConnectionStatus();
  useEffect(() => Session.Linked.setLink(key, variant, status), [key, variant, status]);
  return (
    <>
      <Linked.Slots />
      {children}
    </>
  );
};

type StorePromise = ReturnType<typeof Session.createStore>;

// The session of a linked Core lasts as long as the page, so a change of the option
// keeps the login and the open panels of the Core.
const stores = new Map<string, StorePromise>();

const storeOf = (core: Session.Linked.Core, home?: Session.Core.Core): StorePromise => {
  const existing = stores.get(core.key);
  if (existing != null) return existing;
  const record: Session.Core.Core = {
    ...core,
    username: home?.username ?? "",
    password: home?.password ?? "",
    insecure: true,
    cnsa2: false,
  };
  const store = Session.createStore({
    enablePersistence: false,
    preloadedState: {
      // The first store froze these values, and Drift writes to the ones it gets.
      ...structuredClone(Session.ZERO_STATE),
      [Session.Core.SLICE_NAME]: {
        ...Session.Core.ZERO_SLICE_STATE,
        selected: core.key,
        cores: { [core.key]: record },
        order: [core.key],
      },
    },
  });
  stores.set(core.key, store);
  return store;
};

const OtherScope = ({ core, children }: ScopeProps): ReactElement => {
  // The person logs in once. The other Core takes the same login.
  const home = Session.Core.useSelectSelected();
  const color = Session.Color.useProviderProps();
  const [store] = useState(() => storeOf(core, home));
  const { username = "", password = "" } = home ?? {};
  // A login after the session of the other Core began, such as one after a reload.
  useEffect(() => {
    if (password === "") return;
    store
      .then(({ dispatch, getState }) => {
        const record = getState()[Session.Core.SLICE_NAME].cores[core.key];
        if (record.username === username && record.password === password) return;
        dispatch(Session.Core.set({ ...record, username, password }));
      })
      .catch(console.error);
  }, [store, core.key, username, password]);
  return (
    <Session.Modals.Context>
      <Provider store={store}>
        <Connected color={color}>{children}</Connected>
      </Provider>
    </Session.Modals.Context>
  );
};

interface ConnectedProps extends PropsWithChildren {
  color: Color.ProviderProps;
}

const Connected = ({ color, children }: ConnectedProps): ReactElement => {
  const connParams = Core.useConnParams();
  return (
    <Synnax.Provider connParams={connParams}>
      <Core.TokenKeeper />
      <Color.Provider {...color}>
        <Telem.Provider>
          <Staleness.Provider>
            <Control.Colors>
              <Session.SettledProvider>
                <Modals.Stack>
                  <SelectProject />
                  {children}
                </Modals.Stack>
              </Session.SettledProvider>
            </Control.Colors>
          </Staleness.Provider>
        </Telem.Provider>
      </Color.Provider>
    </Synnax.Provider>
  );
};

// A linked Core opens on its first project.
const SelectProject = (): null => {
  const client = Synnax.use();
  const settled = Session.useSettled();
  const selected = Session.Project.useSelectOptionalSelected();
  const dispatch = Session.useDispatch();
  useEffect(() => {
    if (client == null || !settled || selected != null) return;
    client.projects
      .retrieve({})
      .then(([first]) => {
        if (first != null) dispatch(Session.Project.select(first.key));
      })
      .catch(console.error);
  }, [client, settled, selected]);
  return null;
};

interface ReadyProps extends PropsWithChildren {
  fallback: ReactNode;
}

/** Holds its children back until the Core of the scope answered once. */
export const Ready = ({ fallback, children }: ReadyProps): ReactNode => {
  const client = Synnax.use();
  const settled = Session.useSettled();
  const project = Session.Project.useSelectOptionalSelected();
  if (client == null || !settled || project == null) return fallback;
  return (
    <Access.PermissionsBoundary loading={fallback}>
      {children}
    </Access.PermissionsBoundary>
  );
};

/**
 * Logs in to the other Cores right after the person logged in, while the page still
 * holds the login. Each session is then saved, so it outlives a reload.
 */
export const Logins = (): ReactElement | null => {
  const { details } = Synnax.useConnectionStatus();
  const home = Session.Core.useSelectSelected();
  if (!details.authenticated || home == null || home.password === "") return null;
  return (
    <>
      {Session.Linked.CORES.slice(1).map((core) => (
        <Scope key={core.key} core={core} />
      ))}
    </>
  );
};
