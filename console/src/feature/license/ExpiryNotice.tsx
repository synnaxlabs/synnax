// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { license } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, License as PLicense } from "@synnaxlabs/pluto";
import { type ReactElement, type RefObject, useEffect, useRef } from "react";

import { useExpiry } from "@/feature/license/useExpiry";
import { License } from "@/platform/license";

/** The start of the key of a status about a license that expires. */
export const EXPIRY_KEY_PREFIX = "licenseExpiry";

interface GrantedProps {
  /** The license and day of the last notice. */
  lastRef: RefObject<string | null>;
}

const Granted = ({ lastRef }: GrantedProps): null => {
  const { data } = PLicense.useResult({});
  // A Core with an expired license shows the activation screen instead.
  const lic = data?.state === "ok" ? data.license : undefined;
  const expiry = useExpiry(lic);
  const addStatus = Status.useAdder();
  const jti = lic?.jti;
  const exp = lic?.exp;
  const expired = expiry?.expired;
  const day = expiry?.day;
  useEffect(() => {
    if (jti == null || exp == null || expired == null || day == null) return;
    const current = `${jti}-${day}`;
    if (lastRef.current === current) return;
    lastRef.current = current;
    const date = License.formatExpiry(exp);
    addStatus({
      // The key changes at the expiry, so a closed warning does not hide the next one.
      key: `${EXPIRY_KEY_PREFIX}-${jti}-${expired ? "expired" : "soon"}`,
      variant: "warning",
      name: "Core",
      message: expired ? "License expired" : "License expires soon",
      description: `The license ${expired ? "expired" : "expires"} on ${date}. Get a new key on the License page in Settings.`,
    });
  }, [addStatus, lastRef, jti, exp, expired, day]);
  return null;
};

/**
 * Warns a user who may activate a license before the license of the Core expires: once
 * when the Console starts, then once a day. A warning that the user closes stays
 * closed. Renders nothing.
 */
export const ExpiryNotice = (): ReactElement | null => {
  // Held here, because a lost connection can unmount Granted.
  const lastRef = useRef<string | null>(null);
  const canRead = Access.useRetrieveGranted(license.RESOURCE_ID);
  const canActivate = Access.useUpdateGranted(license.RESOURCE_ID);
  return canRead && canActivate ? <Granted lastRef={lastRef} /> : null;
};
