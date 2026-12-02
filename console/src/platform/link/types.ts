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
// The cluster names the target rather than a Core record, so a link opens through
// whichever Core the person receiving it reaches the cluster with. A web link is the
// served Console's URL with the resource's type and key as query parameters. The page
// talks to the Core that serves it alone, so a web link names no cluster.

export const PREFIX = `synnax://cluster/`;

const TYPE_PARAM = "type";
const KEY_PARAM = "key";

/** @returns the desktop link to the cluster, or to the resource in it. */
export const createDesktop = (clusterKey: string, id?: resource.ID): string =>
  id == null ? `${PREFIX}${clusterKey}` : `${PREFIX}${clusterKey}/${id.type}/${id.key}`;

/** @returns the link to the Console at base, or to the resource on it. */
export const createWeb = (base: string, id?: resource.ID): string => {
  const url = new URL(base);
  url.search = "";
  url.hash = "";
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
    : createWeb(window.location.href, id);

/** @returns url without the parameters of a web link. */
export const strip = (url: string): string => {
  const parsed = new URL(url);
  parsed.searchParams.delete(TYPE_PARAM);
  parsed.searchParams.delete(KEY_PARAM);
  return parsed.toString();
};

export interface Target {
  /** The cluster a desktop link names. A web link opens on the page's Core. */
  clusterKey?: string;
  resource?: { type: string; key: string };
}

const isPresent = (part: string | null): part is string => part != null && part !== "";

const parseDesktop = (url: string): Target | null => {
  const [clusterKey, type, key, ...rest] = url.slice(PREFIX.length).split("/");
  if (!isPresent(clusterKey) || rest.length > 0) return null;
  if (type == null && key == null) return { clusterKey };
  if (!isPresent(type) || !isPresent(key)) return null;
  return { clusterKey, resource: { type, key } };
};

const parseWeb = (url: string): Target | null => {
  if (!URL.canParse(url)) return null;
  const { searchParams } = new URL(url);
  const type = searchParams.get(TYPE_PARAM);
  const key = searchParams.get(KEY_PARAM);
  if (!isPresent(type) || !isPresent(key)) return null;
  return { resource: { type, key } };
};

/** @returns what a desktop or web link opens, or null when url is not a link. */
export const parse = (url: string): Target | null =>
  url.startsWith(PREFIX) ? parseDesktop(url) : parseWeb(url);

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
