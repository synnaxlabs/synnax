// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, status, type Synnax } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { z } from "zod";

import { Analytics } from "@/platform/analytics";
import type { ConnectProps } from "@/platform/device/types";
import { Rack } from "@/platform/rack";

interface Values {
  key?: string;
  name: string;
  rack: rack.Key;
  status?: unknown;
}

type Query = { key: string };

export interface CreateUseConnectFormParams<
  Schema extends z.ZodType<Values>,
> extends Pick<Flux.UseFormParams<Query, Schema>, "beforeValidate"> {
  /** The Flux form hook of the device. */
  useForm: Flux.UseForm<Query, Schema>;
  integration: rack.Integration;
  /** The name of the integration that the reason a rack blocks it shows. */
  name: string;
  /** The integration that the device_connected event holds. Defaults to integration. */
  analyticsKey?: string;
  /** The values of a new device. Its rack is the rack of the props. */
  initialValues: z.infer<Schema>;
  /**
   * Tries the connection that the values describe, from their rack. The form saves only
   * once it passes, or when the user saves anyway.
   * @throws the reason that the connection fails.
   */
  test: (client: Synnax, values: z.infer<Schema>) => Promise<void>;
}

/** @returns the values that a test depends on. A name changes no connection. */
const connectionOf = ({ key: _, name: __, status: ___, ...connection }: Values) =>
  connection;

type Connection = ReturnType<typeof connectionOf>;

/** Why the test of a connection failed. */
interface Failure {
  connection: Connection;
  error: unknown;
}

/**
 * @returns a hook that runs the form of a connect step. The form edits the device of
 * deviceKey, or creates a device on the rack of the props. Connect tests the connection
 * first, unless the user renamed a stored device and changed nothing else. After a
 * failed test the hook gives its error and onSaveAnyway, until the connection changes.
 * A save reports a new device to analytics and closes the step with its key. The hook
 * also returns the rack of the form, and the reason that rack blocks the device.
 */
export const createUseConnectForm = <Schema extends z.ZodType<Values>>({
  useForm,
  integration,
  name,
  analyticsKey = integration,
  initialValues,
  beforeValidate,
  test,
}: CreateUseConnectFormParams<Schema>) => {
  const useConnectForm = ({
    deviceKey,
    rack: defaultRack,
    close,
  }: Pick<ConnectProps, "deviceKey" | "rack" | "close">) => {
    const { capture } = Analytics.use();
    const [failure, setFailure] = useState<Failure | null>(null);
    const [testing, setTesting] = useState(false);
    // The connection that the next save stores without a test.
    const accepted = useRef<Connection | null>(null);
    const closed = useRef(false);
    useEffect(() => {
      closed.current = false;
      return () => {
        closed.current = true;
      };
    }, []);

    const beforeSave = async ({
      client,
      value,
    }: Flux.FormBeforeSaveParams<Query, Schema>): Promise<boolean> => {
      setFailure(null);
      const values = value();
      const connection = connectionOf(values);
      if (deep.equal(accepted.current, connection)) return true;
      setTesting(true);
      let failed = false;
      let error: unknown;
      try {
        await test(client, values);
      } catch (e) {
        failed = true;
        error = e;
      }
      if (closed.current) return false;
      setTesting(false);
      // The save writes the live values, so it needs a test of those.
      const live = connectionOf(value());
      if (!deep.equal(live, connection)) {
        failed = true;
        error = new Error(CHANGED_MESSAGE);
      }
      if (!failed) return true;
      setFailure({ connection: live, error });
      return false;
    };

    const { form, save, saveAsync, ...result } = useForm({
      query: deviceKey == null ? null : { key: deviceKey },
      initialValues: { ...initialValues, rack: defaultRack ?? 0 },
      beforeValidate,
      beforeSave,
      afterSave: ({ get }) => {
        if (deviceKey == null)
          capture("device_connected", { integration: analyticsKey });
        close(get(PATH.key).value);
      },
    });
    const [opened] = useState(() => form.value());

    const isRenamed = () => {
      const values = form.value();
      return (
        deviceKey != null &&
        values.name !== opened.name &&
        deep.equal(connectionOf(values), connectionOf(opened))
      );
    };
    const untested = useSyncExternalStore(form.bind, isRenamed, isRenamed);

    const handleConnect = () => {
      accepted.current = isRenamed() ? connectionOf(form.value()) : null;
      save();
    };
    const handleSaveAnyway = () => {
      accepted.current = connectionOf(form.value());
      save();
    };
    /**
     * Connects with the value at the path. When that fails, the path gets its value
     * back, and the failure stays shown.
     * @returns whether the form saved the device.
     */
    const connectWith = async <V>(path: deep.Target<V>, value: V): Promise<boolean> => {
      const prev = form.get(path).value;
      form.set(path, value);
      accepted.current = null;
      if (await saveAsync()) return true;
      form.set(path, prev);
      const connection = connectionOf(form.value());
      setFailure((f) => (f == null ? null : { ...f, connection }));
      return false;
    };

    const isCurrent = () =>
      failure != null && deep.equal(failure.connection, connectionOf(form.value()));
    const failed = useSyncExternalStore(form.bind, isCurrent, isCurrent);
    const error = failed && result.variant !== "loading" ? failure?.error : undefined;
    const rack = Form.useFieldValue(PATH.rack, { ctx: form });
    const reason = Rack.useBlockedReason({ integration, name, rack });
    const { message, description } = error == null ? result.status : statusOf(error);
    return {
      form,
      rack,
      reason,
      editing: deviceKey != null,
      untested,
      testing,
      error,
      variant: error == null ? result.variant : ("error" as const),
      message,
      description,
      connectWith,
      onConnect: handleConnect,
      // An untested save already saves without a test.
      onSaveAnyway: error == null || untested ? undefined : handleSaveAnyway,
    };
  };
  return useConnectForm;
};

const PATH = deep.path<Values>();

const hasStatus = (error: unknown): error is status.Custom =>
  error instanceof Error && "toStatus" in error;

/** @returns the status that the error holds, or one that says the connection failed. */
const statusOf = (error: unknown): status.Status => {
  const message = hasStatus(error) ? error.toStatus().message : undefined;
  return status.fromException(error, message ?? "Failed to connect");
};

const CHANGED_MESSAGE =
  "The connection changed during the test. Connect again to test it.";
