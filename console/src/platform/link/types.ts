// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax } from "@synnaxlabs/client";

import { Session } from "@/session";

// A desktop link has the form synnax://cluster/<cluster-key> for a cluster or
// synnax://cluster/<cluster-key>/<resource-type>/<resource-key> for another resource.
// A web link is the served Console's URL with the same parts as the query parameters
// cluster, type, and key. The cluster names the target rather than a Core record, so a
// link opens through whichever Core the person receiving it reaches the cluster with.

export const PREFIX = `synnax://cluster/`;

const CLUSTER_PARAM = "cluster";
const TYPE_PARAM = "type";
const KEY_PARAM = "key";
const PARAMS = [CLUSTER_PARAM, TYPE_PARAM, KEY_PARAM];

/** @returns the desktop link to the cluster, or to the resource in it. */
export const createDesktop = (clusterKey: string, id?: resource.ID): string =>
  id == null ? `${PREFIX}${clusterKey}` : `${PREFIX}${clusterKey}/${id.type}/${id.key}`;

/** @returns the link to the cluster, or to a resource in it, on the Console at base. */
export const createWeb = (
  base: string,
  clusterKey: string,
  id?: resource.ID,
): string => {
  const url = new URL(base);
  url.search = "";
  url.hash = "";
  url.searchParams.set(CLUSTER_PARAM, clusterKey);
  if (id != null) {
    url.searchParams.set(TYPE_PARAM, id.type);
    url.searchParams.set(KEY_PARAM, id.key);
  }
  return url.toString();
};

/** @returns the link to the cluster, or to the resource in it, for this runtime. */
export const create = (clusterKey: string, id?: resource.ID): string =>
  Session.Runtime.ENGINE === "tauri"
    ? createDesktop(clusterKey, id)
    : createWeb(window.location.href, clusterKey, id);

/** @returns url without the parameters of a web link. */
export const strip = (url: string): string => {
  const parsed = new URL(url);
  PARAMS.forEach((p) => parsed.searchParams.delete(p));
  return parsed.toString();
};

export interface Target {
  clusterKey: string;
  resource?: { type: string; key: string };
}

const target = (parts: (string | null)[]): Target | null => {
  if (parts.some((p) => p === "")) return null;
  const [clusterKey, type, key] = parts;
  if (clusterKey == null) return null;
  if (type == null && key == null) return { clusterKey };
  if (type == null || key == null) return null;
  return { clusterKey, resource: { type, key } };
};

/** @returns what a desktop or web link opens, or null when url is not a link. */
export const parse = (url: string): Target | null => {
  if (url.startsWith(PREFIX)) {
    const parts = url.slice(PREFIX.length).split("/");
    if (parts.length !== 1 && parts.length !== 3) return null;
    return target(parts);
  }
  if (!URL.canParse(url)) return null;
  const { searchParams } = new URL(url);
  return target(PARAMS.map((p) => searchParams.get(p)));
};

export interface Connect {
  (clusterKey: string): Promise<Synnax>;
}

export interface HandlerParams {
  client: Synnax;
  key: string;
}

export interface Handler {
  (params: HandlerParams): Promise<void>;
}

// UseHandler is a hook that returns a Handler for a single resource type.
export interface UseHandler {
  (): Handler;
}
