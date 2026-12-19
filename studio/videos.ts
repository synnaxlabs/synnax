// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { manifest } from "@/index";

/**
 * A page or release hero: one 1280 x 800 Console still that the docs `Hero` component
 * frames. Batch writes its regions where `Hero` finds them by id.
 */
const hero = (id: string, script: string): manifest.Entry => ({
  id,
  script,
  dsf: 3,
  stills: { regions: `../site/docs/src/components/hero/stills/${id}.json` },
});

/**
 * The production manifest: one entry per docs video or set of stills, keyed by the id
 * the docs site requests. `pnpm batch` produces the light and dark media for every
 * entry; `pnpm upload` pushes them to the docs CDN.
 */
export default manifest.define([
  {
    id: "console/ui-overview/tour",
    script: "scripts/still-ui-overview.ts",
    dsf: 3,
    stills: { regions: "../site/docs/src/components/console/tour/regions.json" },
  },
  { ...hero("releases/0-61-0/hero", "scripts/release-0-61-hero.ts"), serial: true },
  hero("releases/0-61-0/version-guard", "scripts/release-0-61-version-guard.ts"),
  hero("releases/0-61-0/credentials", "scripts/release-0-61-credentials.ts"),
  hero("releases/0-62-0/hero", "scripts/release-0-62-hero.ts"),
  hero("releases/0-62-0/secrets", "scripts/release-0-62-secrets.ts"),
  hero("releases/0-62-0/colors", "scripts/release-0-62-colors.ts"),
  hero("releases/0-62-0/arc", "scripts/release-0-62-arc.ts"),
  hero("console/line-plots/hero", "scripts/still-line-plot-hero.ts"),
  hero("console/schematics/hero", "scripts/still-schematic-hero.ts"),
  hero("console/tables/hero", "scripts/still-table-hero.ts"),
  hero("console/logs/hero", "scripts/still-log-hero.ts"),
  hero("console/visualize/hero", "scripts/still-visualize-hero.ts"),
  hero("console/ranges/hero", "scripts/still-range-hero.ts"),
  hero("control/arc/hero", "scripts/still-arc-hero.ts"),
  hero("console/alarms/hero", "scripts/still-alarm-hero.ts"),
  hero("hardware/hero", "scripts/still-hardware-hero.ts"),
  hero("console/projects/hero", "scripts/still-project-hero.ts"),
  hero("releases/0-60-0/hero", "scripts/release-0-60-hero.ts"),
  hero("releases/0-60-0/read-back", "scripts/release-0-60-read-back.ts"),
  hero("releases/0-60-0/connect-device", "scripts/release-0-60-connect-device.ts"),
  {
    ...hero("blog/labjack-software/hero", "scripts/blog-labjack-hero.ts"),
    serial: true,
  },
  {
    id: "blog/labjack-software/connect",
    script: "scripts/blog-labjack-connect.ts",
    serial: true,
    themed: false,
  },
  {
    id: "blog/labjack-software/read",
    script: "scripts/blog-labjack-read.ts",
    serial: true,
    themed: false,
  },
  {
    id: "blog/labjack-software/plot",
    script: "scripts/blog-labjack-plot.ts",
    serial: true,
    themed: false,
  },
  {
    id: "blog/labjack-software/export",
    script: "scripts/blog-labjack-export.ts",
    serial: true,
    themed: false,
  },
  hero("releases/0-60-0/panel-icons", "scripts/release-0-60-panel-icons.ts"),
  { id: "console/line-plots/toolbar", script: "scripts/line-plot-toolbar.ts" },
  { id: "console/line-plots/slope", script: "scripts/line-plot-slope.ts" },
  { id: "console/logs/example", script: "scripts/log-example.ts" },
  {
    id: "console/schematics/connections",
    script: "scripts/schematic-connections.ts",
  },
  {
    id: "console/schematics/align-items",
    script: "scripts/schematic-align-items.ts",
  },
  {
    id: "console/schematics/edit-several-elements",
    script: "scripts/schematic-edit-several-elements.ts",
  },
  { id: "console/schematics/value", script: "scripts/schematic-value.ts" },
  {
    id: "console/schematics/symbol-create-group",
    script: "scripts/schematic-symbol-create-group.ts",
  },
  {
    id: "console/schematics/symbol-import-svg",
    script: "scripts/schematic-symbol-import-svg.ts",
  },
  { id: "console/schematics/valve", script: "scripts/schematic-valve.ts" },
  // The shot puts the Core's address on screen, so it runs on the port the docs quote.
  {
    id: "console/clusters/connect",
    script: "scripts/clusters-connect.ts",
    port: 9090,
  },
  { id: "client/channels/create", script: "scripts/channels-create.ts" },
  {
    id: "client/channels/create-virtual",
    script: "scripts/channels-create-virtual.ts",
  },
  { id: "client/channels/find", script: "scripts/channels-find.ts" },
  { id: "client/channels/toolbar", script: "scripts/channels-toolbar.ts" },
  { id: "client/channels/rename", script: "scripts/channels-rename.ts" },
  { id: "client/channels/delete", script: "scripts/channels-delete.ts" },
  {
    id: "client/calculated-channels/create",
    script: "scripts/calculated-channels-create.ts",
  },
  {
    id: "client/calculated-channels/edit",
    script: "scripts/calculated-channels-edit.ts",
  },
  { id: "client/ranges/create", script: "scripts/ranges-create.ts" },
  { id: "client/ranges/create-child", script: "scripts/ranges-create-child.ts" },
  { id: "client/ranges/set-metadata", script: "scripts/ranges-set-metadata.ts" },
  { id: "client/ranges/labels", script: "scripts/ranges-labels.ts" },
  { id: "console/workspaces/create", script: "scripts/projects-create.ts" },
  { id: "console/workspaces/load", script: "scripts/projects-load.ts" },
  { id: "console/users/register", script: "scripts/users-register.ts" },
  {
    id: "console/users/modal-change-role",
    script: "scripts/users-modal-change-role.ts",
  },
  {
    id: "control/arc/get-started/create-automation",
    script: "scripts/arc-create-automation.ts",
  },
  {
    id: "control/arc/get-started/first-stages",
    script: "scripts/arc-first-stages.ts",
  },
  { id: "control/arc/get-started/abort", script: "scripts/arc-abort.ts" },
  {
    id: "get-started/sample-project/open",
    script: "scripts/sample-project-open.ts",
  },
  {
    id: "get-started/sample-project/run-test",
    script: "scripts/sample-project-run-test.ts",
  },
  {
    id: "get-started/sample-project/take-control",
    script: "scripts/sample-project-take-control.ts",
  },
  {
    id: "get-started/sample-project/abort",
    script: "scripts/sample-project-abort.ts",
  },
  {
    id: "get-started/install-desktop",
    script: "scripts/still-install-desktop.ts",
    stills: {
      regions: "../site/docs/src/components/media/stills/install-desktop.json",
    },
  },
  { id: "get-started/first-run", script: "scripts/first-run.ts" },
  // The browser snippet shows the Core's port, so it runs on the default port.
  {
    id: "client/connect/desktop",
    script: "scripts/connect-from-code.ts",
    port: 9090,
  },
  {
    id: "desktop/troubleshooting/diagnostics",
    script: "scripts/desktop-diagnostics.ts",
  },
  {
    id: "console/panels/change-icon",
    script: "scripts/still-panel-change-icon.ts",
    dsf: 3,
    stills: {
      regions: "../site/docs/src/components/media/stills/panel-change-icon.json",
    },
  },
  {
    id: "client/ranges/delete",
    script: "scripts/still-range-delete.ts",
    dsf: 3,
    stills: { regions: "../site/docs/src/components/media/stills/range-delete.json" },
  },
  {
    id: "hardware/icds/words",
    script: "scripts/still-icd-words.ts",
    dsf: 3,
    stills: { regions: "../site/docs/src/components/media/stills/icd-words.json" },
  },
  { id: "client/channels/search", script: "scripts/channels-search.ts" },
  {
    id: "console/users/manage-credentials",
    script: "scripts/users-manage-credentials.ts",
  },
  { id: "console/racks/create-key", script: "scripts/racks-create-key.ts" },
  { id: "console/line-plots/range-zoom", script: "scripts/line-plot-range-zoom.ts" },
  { id: "console/line-plots/compare", script: "scripts/line-plot-compare.ts" },
  { id: "console/schematics/tooltip", script: "scripts/schematic-tooltip.ts" },
  { id: "console/statuses/create", script: "scripts/statuses-create.ts" },
  { id: "console/redlines/add", script: "scripts/redlines-add.ts" },
  { id: "hardware/ni/ports-view", script: "scripts/ni-ports-view.ts" },
  { id: "hardware/modbus/connect-serial", script: "scripts/modbus-connect-serial.ts" },
  { id: "hardware/ethercat/sync-mode", script: "scripts/ethercat-sync-mode.ts" },
  {
    id: "hardware/ethercat/startup-parameters",
    script: "scripts/ethercat-startup-parameters.ts",
  },
  { id: "releases/0-61-0/ethercat-sync", script: "scripts/ethercat-sync-mode.ts" },
  { id: "releases/0-61-0/logs", script: "scripts/release-0-61-logs.ts" },
  { id: "releases/0-61-0/arc-modules", script: "scripts/release-0-61-arc-modules.ts" },
  {
    id: "hardware/opc-ua/trust-server-certificate",
    script: "scripts/opcua-trust-server-certificate.ts",
    serial: true,
  },
  {
    id: "hardware/opc-ua/add-folder",
    script: "scripts/opcua-add-folder.ts",
    serial: true,
  },
  {
    id: "hardware/mqtt/connect-broker",
    script: "scripts/mqtt-connect-broker.ts",
    serial: true,
  },
  { id: "hardware/mqtt/read-task", script: "scripts/mqtt-read-task.ts", serial: true },
  {
    id: "hardware/mqtt/write-task",
    script: "scripts/mqtt-write-task.ts",
    serial: true,
  },
  {
    id: "hardware/mqtt/sparkplug-read",
    script: "scripts/mqtt-sparkplug-read.ts",
    serial: true,
  },
  { id: "hardware/mqtt/edge-node", script: "scripts/mqtt-edge-node.ts", serial: true },
  {
    id: "hardware/kafka/connect-cluster",
    script: "scripts/kafka-connect-cluster.ts",
    serial: true,
  },
  {
    id: "hardware/kafka/read-task",
    script: "scripts/kafka-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/kafka/write-task",
    script: "scripts/kafka-write-task.ts",
    serial: true,
  },
  { id: "releases/0-62-0/ranges", script: "scripts/release-0-62-ranges.ts" },
  { id: "releases/0-61-0/mqtt", script: "scripts/mqtt-read-task.ts", serial: true },
  { id: "releases/0-62-0/sift", script: "scripts/sift-upload.ts", serial: true },
  { id: "ranges/sift/connect", script: "scripts/sift-connect.ts", serial: true },
  { id: "ranges/sift/upload", script: "scripts/sift-upload.ts", serial: true },
  {
    id: "ranges/sift/upload-region",
    script: "scripts/sift-upload-region.ts",
    serial: true,
  },
  {
    id: "ranges/sift/stream-task",
    script: "scripts/sift-stream-task.ts",
    serial: true,
  },
  {
    id: "console/tables/redline",
    script: "scripts/still-table-redline.ts",
    dsf: 3,
    stills: { regions: "../site/docs/src/components/media/stills/table-redline.json" },
  },
  {
    id: "console/schematics/symbol-color-regions",
    script: "scripts/still-symbol-color-regions.ts",
    dsf: 3,
    stills: {
      regions: "../site/docs/src/components/media/stills/symbol-color-regions.json",
    },
  },
  {
    id: "control/authority/hand-off",
    script: "scripts/control-authority-hand-off.ts",
  },
  {
    id: "control/manual/absolute-control",
    script: "scripts/control-manual-absolute-control.ts",
  },
  {
    id: "control/arc/start-from-schematic/start-button",
    script: "scripts/control-arc-start-button.ts",
  },
  { id: "console/line-plots/create", script: "scripts/line-plot-create.ts" },
  { id: "console/logs/create", script: "scripts/log-create.ts" },
  { id: "console/schematics/create", script: "scripts/schematic-create.ts" },
  { id: "console/tables/create", script: "scripts/table-create.ts" },
  {
    id: "console/schematics/control-tab",
    script: "scripts/schematic-control-tab.ts",
  },
  { id: "console/panels/create", script: "scripts/panels-create.ts" },
  {
    id: "console/panels/rename-and-delete",
    script: "scripts/panels-rename-and-delete.ts",
  },
  { id: "console/panels/open-tab", script: "scripts/panels-open-tab.ts" },
  { id: "console/panels/split", script: "scripts/panels-split.ts" },
  { id: "console/panels/move", script: "scripts/panels-move.ts" },
  { id: "console/panels/focus", script: "scripts/panels-focus.ts" },
  // Hardware shots run against the simulated Driver in fixtures/hardware.ts.
  { id: "device-drivers/task/task-basic", script: "scripts/tasks-start.ts" },
  { id: "hardware/devices/toolbar", script: "scripts/devices-toolbar.ts" },
  { id: "hardware/devices/connect-picker", script: "scripts/devices-connect.ts" },
  {
    id: "device-drivers/ni/configure-device/ni-configure-device",
    script: "scripts/ni-configure-device.ts",
  },
  {
    id: "device-drivers/labjack/configure-device/lj-configure",
    script: "scripts/labjack-configure-device.ts",
  },
  {
    id: "device-drivers/ethercat/configure-device/ethercat-configure",
    script: "scripts/ethercat-configure-device.ts",
  },
  { id: "hardware/ni/analog-read-task", script: "scripts/ni-analog-read-task.ts" },
  { id: "hardware/ni/analog-write-task", script: "scripts/ni-analog-write-task.ts" },
  { id: "hardware/ni/counter-read-task", script: "scripts/ni-counter-read-task.ts" },
  { id: "hardware/ni/digital-read-task", script: "scripts/ni-digital-read-task.ts" },
  { id: "hardware/ni/digital-write-task", script: "scripts/ni-digital-write-task.ts" },
  { id: "hardware/labjack/read-task", script: "scripts/labjack-read-task.ts" },
  { id: "hardware/labjack/write-task", script: "scripts/labjack-write-task.ts" },
  { id: "hardware/ethercat/read-task", script: "scripts/ethercat-read-task.ts" },
  { id: "hardware/ethercat/write-task", script: "scripts/ethercat-write-task.ts" },
  // The custom devices tutorial runs against fixtures/arduino.ts.
  {
    id: "client/resources/build-device-driver/line-plot",
    script: "scripts/custom-devices-line-plot.ts",
  },
  {
    id: "client/resources/build-device-driver/schematic",
    script: "scripts/custom-devices-schematic.ts",
  },
  {
    id: "client/resources/build-device-driver/console-setup",
    script: "scripts/custom-devices-console-setup.ts",
  },
  // These run the real Driver against a server from fixtures/simulator.ts, on the port
  // the form shows.
  {
    id: "device-drivers/modbus/connect-server/modbus-connect",
    script: "scripts/modbus-connect-server.ts",
    serial: true,
  },
  {
    id: "device-drivers/opc-ua/connect-server/connect-server",
    script: "scripts/opcua-connect-server.ts",
    serial: true,
  },
  {
    id: "hardware/opc-ua/read-task",
    script: "scripts/opcua-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/opc-ua/write-task",
    script: "scripts/opcua-write-task.ts",
    serial: true,
  },
  {
    id: "device-drivers/http/connect-server/connect-server",
    script: "scripts/http-connect-server.ts",
    serial: true,
  },
  {
    id: "hardware/http/read-task",
    script: "scripts/http-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/http/write-task",
    script: "scripts/http-write-task.ts",
    serial: true,
  },
  {
    id: "hardware/serial/connect-port",
    script: "scripts/serial-connect-port.ts",
    serial: true,
  },
  {
    id: "hardware/serial/read-task",
    script: "scripts/serial-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/serial/write-task",
    script: "scripts/serial-write-task.ts",
    serial: true,
  },
  {
    id: "hardware/tcp/connect-server",
    script: "scripts/tcp-connect-server.ts",
    serial: true,
  },
  {
    id: "hardware/tcp/read-task",
    script: "scripts/tcp-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/tcp/write-task",
    script: "scripts/tcp-write-task.ts",
    serial: true,
  },
  {
    id: "hardware/udp/connect-socket",
    script: "scripts/udp-connect-socket.ts",
    serial: true,
  },
  {
    id: "hardware/udp/read-task",
    script: "scripts/udp-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/udp/write-task",
    script: "scripts/udp-write-task.ts",
    serial: true,
  },
  {
    id: "hardware/can/connect-bus",
    script: "scripts/can-connect-bus.ts",
    serial: true,
  },
  {
    id: "hardware/can/read-task",
    script: "scripts/can-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/can/write-task",
    script: "scripts/can-write-task.ts",
    serial: true,
  },
  {
    id: "hardware/modbus/read-task",
    script: "scripts/modbus-read-task.ts",
    serial: true,
  },
  {
    id: "hardware/modbus/write-task",
    script: "scripts/modbus-write-task.ts",
    serial: true,
  },
  {
    id: "device-drivers/pagerduty/alert-task/create",
    script: "scripts/pagerduty-alert-create.ts",
  },
  {
    id: "releases/0-57-0/panels",
    script: "scripts/release-0-57-0-panels.ts",
    themed: false,
  },
  { id: "releases/0-60-0/line-plots", script: "scripts/release-0-60-line-plots.ts" },
  {
    id: "releases/0-60-0/change-symbol",
    script: "scripts/release-0-60-change-symbol.ts",
  },
  {
    id: "releases/0-60-0/table-reorder",
    script: "scripts/release-0-60-table-reorder.ts",
  },
]);
