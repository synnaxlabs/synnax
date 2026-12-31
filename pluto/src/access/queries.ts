// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type access, query, resource, type Synnax } from "@synnaxlabs/client";
import type { destructor } from "@synnaxlabs/x";

import { Flux } from "@/flux";

const PERMISSION_PLURAL_RESOURCE_NAME = "permissions";

export type PermissionsQuery = {
  objects: resource.ID | resource.ID[];
  action: access.Action;
};

const granteeOf = (client: Synnax): access.Grantee | null => {
  const u = client.users.current.watch().getCached();
  return query.isLive(u) ? u : null;
};

const sameGrantee = (a: access.Grantee | null, b: access.Grantee | null): boolean =>
  a?.key === b?.key && a?.role === b?.role;

/**
 * Subscribes for the signed-in user, and moves the subscription each time a different
 * user signs in or the user's role changes. Calls onSwitch after each move.
 */
const subscribeForCurrent = (
  client: Synnax,
  subscribe: (grantee: access.Grantee) => destructor.Destructor,
  onSwitch: () => void,
): destructor.Destructor => {
  let grantee = granteeOf(client);
  let release = grantee == null ? undefined : subscribe(grantee);
  const stop = client.users.current.watch().onChange(() => {
    const next = granteeOf(client);
    if (sameGrantee(next, grantee)) return;
    release?.();
    grantee = next;
    release = next == null ? undefined : subscribe(next);
    onSwitch();
  });
  return () => {
    stop();
    release?.();
  };
};

export interface IsGrantedParams {
  client: Synnax | null;
  query: PermissionsQuery;
}

export const isGranted = ({ client, query }: IsGrantedParams): boolean => {
  if (client == null) return false;
  const grantee = granteeOf(client);
  if (grantee == null) return false;
  return client.access.granted.watch(grantee, query).getCached() === true;
};

export interface IsGrantedExtensionParams extends Omit<IsGrantedParams, "query"> {}

/**
 * Returns the Flux result of a permission query, which tells a grant that is still
 * loading apart from a denial.
 */
export const { useResult: useResultGranted } = Flux.createRetrieve<
  PermissionsQuery,
  boolean
>({
  name: PERMISSION_PLURAL_RESOURCE_NAME,
  // A read that never lands reads as a denial, so a moment of dead connection would
  // lock the subject out of surfaces it can in fact reach.
  retryUnreachable: true,
  retrieve: async ({ client, query }) =>
    await client.access.granted.retrieve(await client.users.current.retrieve(), query),
  onChange: ({ client, query }, handler) =>
    subscribeForCurrent(
      client,
      (grantee) => client.access.granted.watch(grantee, query).onChange(handler),
      () => handler(undefined),
    ),
  getCached: ({ client, query }) => {
    const grantee = granteeOf(client);
    if (grantee == null) return undefined;
    return client.access.granted.watch(grantee, query).getCached();
  },
});

export const useGranted = (query: PermissionsQuery): boolean =>
  useResultGranted(query).data ?? false;

export const useRetrieveGranted = (id: resource.ID | resource.ID[]): boolean =>
  useGranted({ objects: id, action: "retrieve" });

export const useUpdateGranted = (id: resource.ID | resource.ID[]): boolean =>
  useGranted({ objects: id, action: "update" });

export const useDeleteGranted = (id: resource.ID | resource.ID[]): boolean =>
  useGranted({ objects: id, action: "delete" });

export const useCreateGranted = (id: resource.ID | resource.ID[]): boolean =>
  useGranted({ objects: id, action: "create" });

type FilterQuery = { objects: resource.ID[]; action: access.Action };

const grantedAmong = (
  client: Synnax,
  grantee: access.Grantee,
  { objects, action }: FilterQuery,
): resource.ID[] | undefined => {
  const verdicts = objects.map((id) =>
    client.access.granted.watch(grantee, { objects: id, action }).getCached(),
  );
  if (verdicts.some((v) => v == null)) return undefined;
  return objects.filter((_, i) => verdicts[i] === true);
};

const { useResult: useResultFilter } = Flux.createRetrieve<FilterQuery, resource.ID[]>({
  name: PERMISSION_PLURAL_RESOURCE_NAME,
  retryUnreachable: true,
  retrieve: async ({ client, query: { objects, action } }) => {
    const grantee = await client.users.current.retrieve();
    const verdicts = await Promise.all(
      objects.map(
        async (id) =>
          await client.access.granted.retrieve(grantee, { objects: id, action }),
      ),
    );
    return objects.filter((_, i) => verdicts[i]);
  },
  onChange: ({ client, query }, handler) =>
    subscribeForCurrent(
      client,
      (grantee) => {
        const stops = query.objects.map((id) =>
          client.access.granted
            .watch(grantee, { objects: id, action: query.action })
            .onChange(() => handler(grantedAmong(client, grantee, query))),
        );
        return () => stops.forEach((stop) => stop());
      },
      () => handler(undefined),
    ),
  getCached: ({ client, query }) => {
    const grantee = granteeOf(client);
    if (grantee == null) return undefined;
    return grantedAmong(client, grantee, query);
  },
});

/**
 * @returns the resources among the given ones that the user can retrieve, kept live as
 * the grants change. Empty until the grants load.
 */
export const useRetrievable = (ids: resource.ID[]): resource.ID[] =>
  useResultFilter({ objects: ids, action: "retrieve" }).data ?? [];

/**
 * @returns the resources among the given ones that the user can update, kept live as
 * the grants change. Empty until the grants load.
 */
export const useUpdatable = (ids: resource.ID[]): resource.ID[] =>
  useResultFilter({ objects: ids, action: "update" }).data ?? [];

/**
 * @returns the resources among the given ones that the user can create, kept live as
 * the grants change. Empty until the grants load.
 */
export const useCreatable = (ids: resource.ID[]): resource.ID[] =>
  useResultFilter({ objects: ids, action: "create" }).data ?? [];

/**
 * @returns the resources among the given ones that the user may not create, kept live
 * as the grants change. Empty until the grants load.
 */
export const useCreateDenied = (ids: resource.ID[]): resource.ID[] => {
  const { data } = useResultFilter({ objects: ids, action: "create" });
  if (data == null) return [];
  const granted = new Set(data.map((id) => resource.idToString(id)));
  return ids.filter((id) => !granted.has(resource.idToString(id)));
};

export interface GrantedParams extends Omit<IsGrantedParams, "query"> {
  id: resource.ID | resource.ID[];
}

export const viewGranted = ({ id, ...rest }: GrantedParams): boolean =>
  isGranted({ ...rest, query: { objects: id, action: "retrieve" } });

export const updateGranted = ({ id, ...rest }: GrantedParams): boolean =>
  isGranted({ ...rest, query: { objects: id, action: "update" } });

export const deleteGranted = ({ id, ...rest }: GrantedParams): boolean =>
  isGranted({ ...rest, query: { objects: id, action: "delete" } });

export const createGranted = ({ id, ...rest }: GrantedParams): boolean =>
  isGranted({ ...rest, query: { objects: id, action: "create" } });

export type LoadPermissionsQuery = Record<string, never>;

/**
 * useEnsurePermissions suspends until the signed-in user's policies are cached, so a
 * surface mounted below it never reads an empty policy set as a denial. A failed read
 * throws to the surrounding boundary; call useInvalidatePermissions before resetting
 * it, or the settled failure throws again on the next render.
 */
export const {
  useEnsure: useEnsurePermissions,
  useInvalidate: useInvalidatePermissions,
} = Flux.createRetrieve<LoadPermissionsQuery, access.policy.Policy[]>({
  name: PERMISSION_PLURAL_RESOURCE_NAME,
  // No workspace renders until this read lands, so a moment of dead connection must not
  // settle into a wall the subject has to clear by hand.
  retryUnreachable: true,
  retrieve: async ({ client }) => {
    const { role } = await client.users.current.retrieve();
    return (await client.access.policies.watch({ roles: [role] }).retrieve()).records;
  },
  onChange: ({ client }, handler) =>
    subscribeForCurrent(
      client,
      ({ role }) =>
        client.access.policies
          .watch({ roles: [role] })
          .onChange((w) => handler(w?.records)),
      () => handler(undefined),
    ),
  getCached: ({ client }) => {
    const grantee = granteeOf(client);
    if (grantee == null) return undefined;
    return client.access.policies.watch({ roles: [grantee.role] }).getCached()?.records;
  },
});
