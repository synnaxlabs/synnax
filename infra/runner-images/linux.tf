# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


# The image of the Ubuntu CI runners. It builds as the Windows one does (main.tf), with
# the same machine settings, role, and security group. To build an image:
#   aws imagebuilder start-image-pipeline-execution --region us-east-1 \
#     --image-pipeline-arn "$(terraform output -raw linux_pipeline_arn)"
#
# A new machine cannot register until it has all of these:
#   1. GITHUB_PAT in /etc/github-runner.env. No script sets it.
#   2. Its runner name, `<pool prefix>-<instance ID>`, in
#      /opt/runner-telemetry/runner_name.txt. The agent starts no runner without a name.
#   3. The Name tag of a pool and the RunnerOS tag.
#   4. The agent and the start script, from an agents deploy of `Deploy - Runners`.
# It installs security updates at its first boot, before all of that. Launch it with no
# key pair.

locals {
  linux_name = "synnax-runner-linux"
  scripts    = "${path.module}/../../scripts/runners"
  # Image Builder takes 16,000 characters for one component, so the updates have their
  # own, compressed. They go first: they mask the package timers of Ubuntu and keep apt
  # from restarting services. Ubuntu's own Python runs the script until an agents deploy
  # brings uv.
  linux_updates_data = yamlencode({
    schemaVersion = "1.0"
    phases = [{
      name = "build"
      steps = [{
        name   = "Install"
        action = "ExecuteBash"
        inputs = {
          commands = [join("\n", [
            "set -euo pipefail",
            "dir=/opt/runner-telemetry",
            "mkdir -p $dir",
            "script=$dir/security_updates.py",
            "base64 -d <<< '${local.linux_updates.script}' | gzip -d > $script",
            "install=$(base64 -d <<< '${local.linux_updates.install}' | gzip -d)",
            "bash -c \"$install\" updates_install \"/usr/bin/python3 $script\"",
          ])]
        }
      }]
    }]
  })
  linux_updates = {
    script  = base64gzip(file("${local.scripts}/security_updates.py"))
    install = base64gzip(file("${local.scripts}/updates_install.sh"))
  }
  linux_tools_data = yamlencode({
    schemaVersion = "1.0"
    phases = [
      {
        name = "build"
        steps = [{
          name           = "Install"
          action         = "ExecuteBash"
          timeoutSeconds = 3600
          inputs         = { commands = [file("${path.module}/install_linux.sh")] }
        }]
      },
      {
        name = "test"
        steps = [{
          name   = "Test"
          action = "ExecuteBash"
          inputs = {
            commands = [join("\n", [
              "export USE_BAZEL_VERSION=${local.bazel}",
              file("${path.module}/test_linux.sh"),
            ])]
          }
        }]
      },
    ]
  })
  # In the order of the recipe. The versions are hashes, as in main.tf.
  linux_components = [
    { name = "${local.linux_name}-updates", data = local.linux_updates_data },
    { name = local.linux_name, data = local.linux_tools_data },
  ]
  linux_component = {
    platform              = "Linux"
    supported_os_versions = ["Ubuntu 24.04"]
  }
  linux_component_versions = {
    for c in local.linux_components : c.name => join(".", [
      "1.0", parseint(substr(sha256(jsonencode([local.linux_component, c])), 0, 7), 16),
    ])
  }
  linux_recipe = {
    components = [
      for c in local.linux_components : [c.name, local.linux_component_versions[c.name]]
    ]
    parent_image = join(":", [
      "arn:aws:imagebuilder", local.region,
      "aws:image/ubuntu-server-24-lts-x86/x.x.x",
    ])
    device_name = "/dev/sda1"
    # A launch can make the disk larger, and cloud-init then grows the file system.
    ebs = {
      volume_size           = 20
      volume_type           = "gp3"
      encrypted             = true
      delete_on_termination = true
    }
  }
  linux_recipe_version = join(".", [
    "1.0", parseint(substr(sha256(jsonencode(local.linux_recipe)), 0, 7), 16),
  ])
}

resource "aws_imagebuilder_component" "linux" {
  for_each              = { for c in local.linux_components : c.name => c.data }
  name                  = each.key
  version               = local.linux_component_versions[each.key]
  platform              = local.linux_component.platform
  supported_os_versions = local.linux_component.supported_os_versions
  data                  = each.value
  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_imagebuilder_image_recipe" "linux" {
  name         = local.linux_name
  version      = local.linux_recipe_version
  parent_image = local.linux_recipe.parent_image
  dynamic "component" {
    for_each = local.linux_components
    content {
      component_arn = aws_imagebuilder_component.linux[component.value.name].arn
    }
  }
  block_device_mapping {
    device_name = local.linux_recipe.device_name
    ebs {
      volume_size           = local.linux_recipe.ebs.volume_size
      volume_type           = local.linux_recipe.ebs.volume_type
      encrypted             = local.linux_recipe.ebs.encrypted
      delete_on_termination = local.linux_recipe.ebs.delete_on_termination
    }
  }
  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_imagebuilder_distribution_configuration" "linux" {
  name = local.linux_name
  distribution {
    region = local.region
    ami_distribution_configuration {
      name = "runner-linux-{{ imagebuilder:buildDate }}"
    }
  }
}

resource "aws_imagebuilder_image_pipeline" "linux" {
  name                             = local.linux_name
  image_recipe_arn                 = aws_imagebuilder_image_recipe.linux.arn
  infrastructure_configuration_arn = aws_imagebuilder_infrastructure_configuration.build.arn
  distribution_configuration_arn   = aws_imagebuilder_distribution_configuration.linux.arn
  image_tests_configuration {
    image_tests_enabled = true
    timeout_minutes     = 60
  }
}

output "linux_pipeline_arn" {
  value = aws_imagebuilder_image_pipeline.linux.arn
}
