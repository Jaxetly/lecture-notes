locals {
  source_files = sort(concat(
    ["Dockerfile", "go.mod", "go.sum", "scripts/publish.sh"],
    tolist(fileset("${path.module}/..", "cmd/server/**")),
    tolist(fileset("${path.module}/..", "internal/**"))
  ))
  tag = substr(sha256(jsonencode({
    for file in local.source_files : file => filesha256("${path.module}/../${file}")
    if !endswith(file, "_test.go")
  })), 0, 24)
  image = "cr.yandex/${yandex_container_registry.notes.id}/${var.prefix}-notes:${local.tag}"
}

resource "terraform_data" "image" {
  triggers_replace = local.image
  provisioner "local-exec" {
    command     = "bash ../scripts/publish.sh"
    environment = { IMAGE = local.image }
  }
}

resource "yandex_serverless_container" "app" {
  for_each           = local.runtime_accounts
  name               = "${var.prefix}-${each.key}"
  folder_id          = var.folder_id
  service_account_id = each.value
  memory             = each.key == "web" ? 512 : 2048
  cores              = each.key == "web" ? 1 : 2
  concurrency        = each.key == "web" ? 8 : 1
  execution_timeout  = each.key == "web" ? "30s" : "240s"

  image {
    url = local.image
    environment = {
      MODE         = each.key
      TABLE_PREFIX = var.prefix
      YDB_ENDPOINT = yandex_ydb_database_serverless.notes.ydb_full_endpoint
      FOLDER_ID    = var.folder_id
      BUCKET       = yandex_storage_bucket.notes.bucket
      VIDEO_DIR    = "/mnt/video"
    }
  }

  metadata_options {
    gce_http_endpoint = 1
  }

  dynamic "mounts" {
    for_each = each.key == "worker" ? [1] : []
    content {
      mount_point_path = "/mnt/video"
      mode             = "ro"
      object_storage {
        bucket = yandex_storage_bucket.notes.bucket
        prefix = "tmp/"
      }
    }
  }

  depends_on = [
    terraform_data.image, yandex_container_registry_iam_binding.pull,
    yandex_ydb_table.notes, yandex_ydb_database_iam_binding.runtime,
    yandex_storage_bucket_iam_binding.worker, yandex_storage_bucket_iam_binding.web
  ]
}

resource "yandex_serverless_container_iam_member" "invoke" {
  for_each     = { web = "gateway", worker = "timer" }
  container_id = yandex_serverless_container.app[each.key].id
  role         = "serverless-containers.containerInvoker"
  member       = "serviceAccount:${yandex_iam_service_account.app[each.value].id}"
}

resource "yandex_serverless_triggers" "timer" {
  name      = "${var.prefix}-tick"
  folder_id = var.folder_id
  source = {
    timer = { cron_expression = "* * * * ? *" }
  }
  action = [{
    invoke_container = {
      container_id       = yandex_serverless_container.app["worker"].id
      service_account_id = yandex_iam_service_account.app["timer"].id
      path               = "/tick"
    }
  }]
  depends_on = [yandex_serverless_container_iam_member.invoke]
}

resource "yandex_api_gateway" "notes" {
  folder_id = var.folder_id
  name      = "${var.prefix}-api"
  spec = jsonencode({
    openapi = "3.0.0"
    info    = { title = "Генератор конспектов лекций", version = "1.0" }
    paths = {
      for path, methods in {
        "/"              = { get = "home" }
        "/healthz"       = { get = "health" }
        "/static/{file}" = { get = "staticFile" }
        "/jobs"          = { get = "history", post = "createJob" }
        "/jobs/{id}/pdf" = { get = "downloadPDF" }
        } : path => {
        for verb, operation in methods : verb => {
          operationId = operation
          parameters = [for name in ["file", "id"] : {
            name = name, in = "path", required = true, schema = { type = "string" }
          } if strcontains(path, "{${name}}")]
          responses = verb == "post" ? { "303" = { description = "See Other" } } : { "200" = { description = "OK" } }
          x-yc-apigateway-integration = {
            type               = "serverless_containers"
            container_id       = yandex_serverless_container.app["web"].id
            service_account_id = yandex_iam_service_account.app["gateway"].id
          }
        }
      }
    }
  })
  depends_on = [yandex_serverless_container_iam_member.invoke]
}

output "site_url" {
  value = "https://${yandex_api_gateway.notes.domain}/"
}
