// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation, status } from "@synnaxlabs/client";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { semver, url } from "@synnaxlabs/x";
import { getVersion } from "@tauri-apps/api/app";
import { invoke } from "@tauri-apps/api/core";
import { Update } from "@tauri-apps/plugin-updater";

import { isDev, isDevBuild } from "@/platform/version/build";
import { format } from "@/platform/version/format";
import { Session } from "@/session";

const MANIFEST_PATH = "/console/update/latest.json";

export const STATUS_KEY_PREFIX = "versionUpdate";

/**
 * An update that the Console can install. A downgrade installs an older Console. A
 * breaking update takes the Console past the minor version of the Core at coreVersion.
 */
export type Available =
  | { update: Update; variant: "upgrade" | "downgrade" }
  | { update: Update; variant: "breaking"; coreVersion: string };

/**
 * An update that the Console refuses: a downgrade over an insecure connection to the
 * Core, or a release that lacks a signature.
 */
export interface Blocked {
  variant: "blocked";
  status: status.Status;
}

type Metadata = ConstructorParameters<typeof Update>[0];

type Served = Metadata & {
  downgrade: boolean;
  signed: boolean;
};

/** Returns the newest release when it is newer than the running Console, else null. */
const checkLatest = async (): Promise<Update | null> => {
  const latest = await invoke<Metadata | null>("updater_check_latest");
  return latest == null ? null : new Update(latest);
};

/** The Core that the Console checks for updates. */
export interface Target {
  /** The URL of the Console update manifest that the Core serves. */
  endpoint: string;
  /** The version that the Core reports. */
  version: string;
  /** True when the Console connects to the Core over TLS. */
  secure: boolean;
  /** True when the Console reaches the Core through its CNSA 2.0 proxy. */
  cnsa2: boolean;
  /** The SHA-256 of the CA certificate that a person accepted for the Core. */
  ca?: string;
  /** True when the user may take the Console past the minor version of the Core. */
  latestGranted: boolean;
}

/** Returns the connected Core as an update target, or null before a check reports. */
export const useTarget = (): Target | null => {
  const core = Session.Core.useSelectSelected();
  const { nodeVersion } = Synnax.useConnectionStatus().details;
  const latestGranted = Access.useUpdateGranted(installation.RESOURCE_ID);
  if (core == null || nodeVersion == null) return null;
  const scheme = core.insecure ? "http" : "https";
  return {
    endpoint: `${scheme}://${url.formatAddress(core.host, core.port)}${MANIFEST_PATH}`,
    version: nodeVersion,
    secure: !core.insecure,
    cnsa2: core.cnsa2,
    ca: core.ca,
    latestGranted,
  };
};

/**
 * Finds the update that the Console offers, or null. The update is breaking when it
 * takes a granted user past the minor version of the Core. Returns a Blocked when the
 * Core is at an older minor version and the connection to it is not secure, or when the
 * release of the Core lacks a signature.
 */
export const find = async (
  target: Target | null,
): Promise<Available | Blocked | null> => {
  if (Session.Runtime.ENGINE !== "tauri" || (await isDevBuild())) return null;
  if (Session.Runtime.CORE_EMBEDDED) {
    const update = await checkLatest();
    return update == null ? null : { update, variant: "upgrade" };
  }
  if (target == null) return null;
  const served = await invoke<Served | null>("updater_check", {
    endpoint: target.endpoint,
    coreVersion: target.version,
    secure: target.secure,
    cnsa2: target.cnsa2,
    ca: target.ca,
  });
  if (served != null) {
    const update = new Update(served);
    if (!served.signed) {
      await update.close();
      return {
        variant: "blocked",
        status: status.create({
          variant: "warning",
          name: "Console",
          message: `Cannot install Console ${served.version} automatically`,
          description: `Console ${served.version} does not have both the Ed25519 and the ML-DSA signature, because it is older than these signatures. Install it by hand.`,
        }),
      };
    }
    return { update, variant: served.downgrade ? "downgrade" : "upgrade" };
  }
  if (isDev(target.version)) return null;
  if (!target.secure) {
    const current = await getVersion();
    if (semver.older(target.version, current, { patchIgnored: true }))
      return {
        variant: "blocked",
        status: status.create({
          variant: "warning",
          name: "Console",
          message: "Cannot downgrade over an insecure connection",
          description: `Core ${format(target.version)} is older than Console ${format(current)}. Install Console ${format(target.version)} by hand, or connect to the Core over TLS to downgrade.`,
        }),
      };
  }
  if (!target.latestGranted) return null;
  let latest: Update | null;
  try {
    latest = await checkLatest();
  } catch (error) {
    // A network with no internet access cannot reach the docs site.
    console.warn(error);
    return null;
  }
  if (latest == null) return null;
  if (semver.newer(latest.version, target.version, { patchIgnored: true }))
    return { update: latest, variant: "breaking", coreVersion: target.version };
  await latest.close();
  return null;
};
