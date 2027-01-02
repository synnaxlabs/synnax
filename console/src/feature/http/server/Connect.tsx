// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Device } from "@/feature/http/device";
import { HealthCheckSection } from "@/feature/http/server/HealthCheck";
import { formPath, INITIAL_VALUES, useForm } from "@/feature/http/server/queries";
import {
  isHealthCheckFailure,
  testConnection,
} from "@/feature/http/server/testConnection";
import { Device as PlatformDevice } from "@/platform/device";
import { HTTP } from "@/platform/http";
import { TLS } from "@/platform/tls";

const useConnectForm = PlatformDevice.createUseConnectForm({
  useForm,
  integration: Device.INTEGRATION_KEY,
  name: "HTTP",
  initialValues: INITIAL_VALUES,
  test: testConnection,
});

const TIMING_PATHS = [formPath.timeout, formPath.connectTimeout];

const summarizeTiming: Form.OptionalSectionProps["summarize"] = (get) => {
  const [timeout, connectTimeout] = TIMING_PATHS.map((path) =>
    new TimeSpan(get(path).value).toString(),
  );
  return `${timeout} timeout, ${connectTimeout} connect timeout`;
};

const REQUEST_PATHS = [formPath.maxConcurrentRequests];

const summarizeRequests: Form.OptionalSectionProps["summarize"] = (get) =>
  `${get(formPath.maxConcurrentRequests).value} at once`;

const SecurityFields = (): ReactElement => {
  const name = Form.useFieldValue(formPath.name) || TITLE;
  const rack = Form.useFieldValue(formPath.rack);
  return (
    <>
      <HTTP.AuthenticationField path={formPath.auth} rack={rack} name={name} />
      <TLS.EncryptionField path={formPath.transport} rack={rack} name={name} />
    </>
  );
};

interface TimeoutFieldProps {
  path: deep.Target<number>;
  label: string;
}

/** Stores nanoseconds, and reads a number typed alone as seconds. */
const TimeoutField = ({ path, label }: TimeoutFieldProps): ReactElement => {
  const check = (span: TimeSpan): string | null => {
    if (span.lessThan(TimeSpan.milliseconds(10)))
      return `${label} must be 10ms or more`;
    if (span.greaterThan(TimeSpan.HOUR)) return `${label} must be 1h or less`;
    return null;
  };
  return (
    <Form.Field<number> path={path} label={label} padHelpText={false}>
      {(p) => (
        <Input.TimeSpan
          {...p}
          inline
          unit={TimeSpan.SECOND}
          precision={TimeSpan.NANOSECOND}
          check={check}
        />
      )}
    </Form.Field>
  );
};

/** The connect form of a typed HTTP server. Closes with the key of the server. */
const Connect = (props: PlatformDevice.ConnectProps): ReactElement => {
  const result = useConnectForm(props);
  return (
    <PlatformDevice.ConnectForm
      fullHeight={PlatformDevice.CONNECT_FULL_HEIGHT}
      {...result}
      icon={<Icon.Logo.HTTP />}
      title={TITLE}
      namePlaceholder="Server name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <PlatformDevice.RackField integration={Device.INTEGRATION_KEY} />
        <TLS.AddressField
          path={formPath.address}
          transport={formPath.transport}
          ports={PORTS}
          schemes={SCHEMES}
          urlPath={formPath.basePath}
        />
        <Form.TextField
          path={formPath.basePath}
          label="Base path"
          padHelpText={false}
          inputProps={BASE_PATH_INPUT_PROPS}
        />
      </Form.Section>
      <Form.Section title="Security">
        <SecurityFields />
      </Form.Section>
      <HealthCheckSection failed={isHealthCheckFailure(result.error)} />
      <Form.OptionalSection
        title="Timing"
        paths={TIMING_PATHS}
        summarize={summarizeTiming}
        defaults={INITIAL_VALUES}
      >
        <TimeoutField path={formPath.timeout} label="Timeout" />
        <TimeoutField path={formPath.connectTimeout} label="Connect timeout" />
      </Form.OptionalSection>
      <Form.OptionalSection
        title="Requests"
        paths={REQUEST_PATHS}
        summarize={summarizeRequests}
        defaults={INITIAL_VALUES}
      >
        <Form.NumericField
          path={formPath.maxConcurrentRequests}
          label="Max concurrent"
          padHelpText={false}
          inputProps={MAX_CONCURRENT_INPUT_PROPS}
        />
      </Form.OptionalSection>
    </PlatformDevice.ConnectForm>
  );
};

const TITLE = "HTTP server";

export const NETWORK: PlatformDevice.Network = {
  key: Device.INTEGRATION_KEY,
  name: "HTTP",
  title: TITLE,
  description: "Poll and send messages to an HTTP API.",
  icon: <Icon.Logo.HTTP />,
  make: Device.MAKE,
  scanType: Device.SCAN_TYPE,
  location: { shape: "address", hiddenSchemes: ["http://", "https://"] },
  Connect,
};

export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  Device.INTEGRATION_KEY,
);

const PORTS = { plaintext: 80, tls: 443 } as const;

const SCHEMES = { plaintext: "http", tls: "https" } as const;

const BASE_PATH_INPUT_PROPS = { placeholder: "None" } as const;

const MAX_CONCURRENT_INPUT_PROPS = {
  bounds: { lower: 1, upper: 64 },
  integer: true,
} as const;
