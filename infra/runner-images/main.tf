# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.


# The image of the Windows CI runners. EC2 Image Builder starts from Amazon's newest
# patched Windows Server 2025, runs install_windows.ps1 and Sysprep, then launches the
# result and runs test_windows.ps1 on it. An image that fails the tests is not released.
#
# The pipeline has no schedule, so `terraform apply` builds nothing. To build an image:
#   aws imagebuilder start-image-pipeline-execution --region us-east-1 \
#     --image-pipeline-arn "$(terraform output -raw windows_pipeline_arn)"
#
# The image holds no secret and no runner identity. A new machine cannot register until
# it has all of these:
#   1. The machine variable GITHUB_PAT. No script sets it.
#   2. Its runner name, `<pool prefix>-<instance ID>`, in
#      C:\runner-telemetry\runner_name.txt. The agent starts no runner without a name.
#   3. The Name tag of a pool and the RunnerOS tag.
#   4. The agent and the start script, from an agents deploy of `Deploy - Runners`.
# Launch it with no key pair, so that SSM is the only way in. A build bot also needs the
# NVMeScratch task, which agent_install.ps1 looks for. The image leaves the task out,
# because it fails on a test bot, which has no instance store.

terraform {
  required_version = ">= 1.10"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
  backend "s3" {
    bucket       = "synnax-agents-tfstate"
    key          = "runner-images/terraform.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}

provider "aws" {
  region = local.region
  default_tags {
    tags = { owner = "runners" }
  }
}

locals {
  region = "us-east-1"
  name   = "synnax-runner-windows"
  bazel  = trimspace(file("${path.module}/../../.bazelversion"))
  data = yamlencode({
    schemaVersion = "1.0"
    phases = [
      {
        name = "build"
        steps = [
          {
            name           = "Install"
            action         = "ExecutePowerShell"
            timeoutSeconds = 7200
            inputs         = { commands = [file("${path.module}/install_windows.ps1")] }
          },
          { name = "Reboot", action = "Reboot" },
        ]
      },
      {
        name = "test"
        steps = [{
          name   = "Test"
          action = "ExecutePowerShell"
          inputs = {
            commands = [join("\n", [
              "$env:USE_BAZEL_VERSION = '${local.bazel}'",
              file("${path.module}/test_windows.ps1"),
            ])]
          }
        }]
      },
    ]
  })
  # Every input of the component and of the recipe. A version of either cannot change, so
  # each version is a hash of all the inputs. A version part must be less than 2^30.
  component = {
    platform              = "Windows"
    supported_os_versions = ["Microsoft Windows Server 2025"]
    data                  = local.data
  }
  recipe = {
    component = local.component_version
    parent_image = join(":", [
      "arn:aws:imagebuilder", local.region,
      "aws:image/windows-server-2025-english-full-base-x86/x.x.x",
    ])
    device_name = "/dev/sda1"
    # A launch can make the disk larger. A snapshot costs only the blocks written.
    ebs = {
      volume_size           = 60
      volume_type           = "gp3"
      encrypted             = true
      delete_on_termination = true
    }
  }
  component_version = join(".", [
    "1.0", parseint(substr(sha256(jsonencode(local.component)), 0, 7), 16),
  ])
  recipe_version = join(".", [
    "1.0", parseint(substr(sha256(jsonencode(local.recipe)), 0, 7), 16),
  ])
}

data "aws_vpc" "default" {
  default = true
}

data "aws_subnet" "build" {
  vpc_id            = data.aws_vpc.default.id
  availability_zone = "${local.region}a"
  default_for_az    = true
}

resource "aws_security_group" "build" {
  name        = local.name
  description = "Runner image builds: web egress only, reached through SSM"
  vpc_id      = data.aws_vpc.default.id
}

resource "aws_vpc_security_group_egress_rule" "web" {
  for_each          = toset(["80", "443"])
  security_group_id = aws_security_group.build.id
  ip_protocol       = "tcp"
  from_port         = each.value
  to_port           = each.value
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_iam_role" "build" {
  name = local.name
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy_attachment" "build" {
  for_each = toset([
    "AmazonSSMManagedInstanceCore", "EC2InstanceProfileForImageBuilder",
  ])
  role       = aws_iam_role.build.name
  policy_arn = "arn:aws:iam::aws:policy/${each.value}"
}

# AmazonSSMManagedInstanceCore can read every parameter, such as the fleet secrets.
resource "aws_iam_role_policy" "deny_secrets" {
  name = "DenyRunnerSecrets"
  role = aws_iam_role.build.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect = "Deny"
      Action = [
        "ssm:GetParameter",
        "ssm:GetParameters",
        "ssm:GetParametersByPath",
        "ssm:GetParameterHistory",
      ]
      Resource = "*"
    }]
  })
}

resource "aws_iam_instance_profile" "build" {
  name = local.name
  role = aws_iam_role.build.name
}

resource "aws_imagebuilder_component" "windows" {
  name                  = local.name
  version               = local.component_version
  platform              = local.component.platform
  supported_os_versions = local.component.supported_os_versions
  data                  = local.component.data
  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_imagebuilder_image_recipe" "windows" {
  name         = local.name
  version      = local.recipe_version
  parent_image = local.recipe.parent_image
  component {
    component_arn = aws_imagebuilder_component.windows.arn
  }
  block_device_mapping {
    device_name = local.recipe.device_name
    ebs {
      volume_size           = local.recipe.ebs.volume_size
      volume_type           = local.recipe.ebs.volume_type
      encrypted             = local.recipe.ebs.encrypted
      delete_on_termination = local.recipe.ebs.delete_on_termination
    }
  }
  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_imagebuilder_infrastructure_configuration" "build" {
  name                          = local.name
  instance_types                = ["m6i.large"]
  instance_profile_name         = aws_iam_instance_profile.build.name
  subnet_id                     = data.aws_subnet.build.id
  security_group_ids            = [aws_security_group.build.id]
  terminate_instance_on_failure = true
  instance_metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }
}

# One region only: each further region stores another copy.
resource "aws_imagebuilder_distribution_configuration" "windows" {
  name = local.name
  distribution {
    region = local.region
    ami_distribution_configuration {
      name = "runner-windows-{{ imagebuilder:buildDate }}"
    }
  }
}

resource "aws_imagebuilder_image_pipeline" "windows" {
  name                             = local.name
  image_recipe_arn                 = aws_imagebuilder_image_recipe.windows.arn
  infrastructure_configuration_arn = aws_imagebuilder_infrastructure_configuration.build.arn
  distribution_configuration_arn   = aws_imagebuilder_distribution_configuration.windows.arn
  image_tests_configuration {
    image_tests_enabled = true
    timeout_minutes     = 60
  }
}

output "windows_pipeline_arn" {
  value = aws_imagebuilder_image_pipeline.windows.arn
}
