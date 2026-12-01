// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, device, type resource } from "@synnaxlabs/client";
import { Device, Flux } from "@synnaxlabs/pluto";
import { type record, verbs } from "@synnaxlabs/x";

import { configuredProperties } from "@/platform/device/types";

/** The fields of a found device that the configure form and menu items read. */
export interface Configurable {
  key: string;
  name: string;
  /** The prefix of the device's channel names. Absent until the user sets it. */
  identifier?: string;
  /**
   * Where the device sits, such as an NI-DAQmx alias. Empty when it has no location.
   */
  location: string;
  /** Whether the user has named the device and set its identifier. */
  configured: boolean;
  /** @returns the identifiers that the form suggests for the device under a name. */
  suggestIdentifiers: (name: string) => string[];
}

/** A save of the name and identifier of a found device. */
export interface SaveParams {
  key: string;
  name: string;
  identifier: string;
}

/** A change of the identifier of a configured device. */
export interface ChangeIdentifierParams {
  key: string;
  identifier: string;
}

/** Binds the configure form and menu items to the table that stores a device. */
export interface Adapter {
  /** The make that analytics records when the user configures a device. */
  make: string;
  resourceID: (key: string) => resource.ID;
  /** Suspends until the device loads. */
  use: (key: string) => Configurable;
  /** Saves the name and identifier and marks the device configured. */
  useSave: Flux.UseUpdate<SaveParams>;
  /** Writes the identifier and keeps the other stored fields. */
  useChangeIdentifier: Flux.UseUpdate<ChangeIdentifierParams>;
}

export interface CreateLegacyAdapterArgs {
  make: string;
  /** The properties a device starts with when the user configures it. */
  zeroProperties: record.Unknown;
  /** The schemas of the device, of which only the properties are read. */
  schemas: Pick<device.DeviceSchemas, "properties">;
  /**
   * @returns the identifiers that the form suggests for the device, which holds the
   * name that the user entered.
   */
  suggestIdentifiers: (device: device.Device) => string[];
}

/** Creates an {@link Adapter} over the generic device table. */
export const createLegacyAdapter = ({
  make,
  zeroProperties,
  schemas,
  suggestIdentifiers,
}: CreateLegacyAdapterArgs): Adapter => {
  const useConfigurable = (key: string): Configurable => {
    const dev = Device.use({ key });
    const { identifier } = dev.properties ?? {};
    return {
      key,
      name: dev.name,
      location: dev.location,
      configured: dev.configured,
      identifier: typeof identifier === "string" ? identifier : "",
      suggestIdentifiers: (name) => suggestIdentifiers({ ...dev, name }),
    };
  };
  return {
    make,
    resourceID: device.resourceID,
    use: useConfigurable,
    useSave: Flux.createUpdate<SaveParams>({
      name: "device",
      verbs: verbs.UPDATE,
      update: async ({ client, data }) => {
        const { key, name, identifier } = data;
        const prev = await client.devices.retrieve({ key });
        const next = {
          ...prev,
          configured: true,
          name,
          properties: configuredProperties(
            prev.properties,
            zeroProperties,
            schemas,
            identifier,
          ),
        };
        const edits = actions.diffFields(device.deviceZ(), prev, next, [
          "name",
          "configured",
          "properties",
        ]);
        if (edits.length > 0) await client.devices.dispatch(key, edits);
        return data;
      },
    }).useUpdate,
    useChangeIdentifier: Flux.createUpdate<ChangeIdentifierParams>({
      name: "device identifier",
      verbs: { present: "change", past: "changed", participle: "changing" },
      update: async ({ client, data }) => {
        const { key, identifier } = data;
        await client.devices.dispatch(
          key,
          device.set({ path: ["properties", "identifier"], value: identifier }),
        );
        return data;
      },
    }).useUpdate,
  };
};
