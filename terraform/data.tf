resource "yandex_ydb_database_serverless" "notes" {
  name      = "${var.prefix}-notes"
  folder_id = var.folder_id

  serverless_database {
    enable_throttling_rcu_limit = true
    throttling_rcu_limit        = 50
    storage_size_limit          = 1
  }
}

locals {
  tables = {
    jobs = {
      key = ["id"]
      columns = {
        id                = "Utf8"
        title             = "Utf8"
        source_url        = "Utf8"
        created_at        = "Timestamp"
        status            = "Utf8"
        stage             = "Utf8"
        version           = "Uint64"
        ready_at          = "Timestamp"
        attempt           = "Uint32"
        operation_id      = "Utf8"
        intermediate_keys = "Json"
        pdf_key           = "Utf8"
        error_ru          = "Utf8"
        finished_at       = "Timestamp"
      }
    }
    queue = {
      key = ["ready_at", "job_id"]
      columns = {
        ready_at = "Timestamp"
        job_id   = "Utf8"
      }
    }
  }
}

resource "yandex_ydb_table" "notes" {
  for_each          = local.tables
  connection_string = yandex_ydb_database_serverless.notes.ydb_full_endpoint
  path              = "${var.prefix}-${each.key}"
  primary_key       = each.value.key

  dynamic "column" {
    for_each = each.value.columns
    content {
      name     = column.key
      type     = column.value
      not_null = contains(each.value.key, column.key)
    }
  }
}

resource "yandex_container_registry" "notes" {
  name      = "${var.prefix}-registry"
  folder_id = var.folder_id
}

resource "yandex_iam_service_account" "app" {
  for_each  = toset(["gateway", "timer", "web"])
  name      = "${var.prefix}-${each.key}"
  folder_id = var.folder_id
}

locals {
  runtime_accounts = {
    worker = yandex_iam_service_account.worker.id
    web    = yandex_iam_service_account.app["web"].id
  }
  runtime_members = [for id in local.runtime_accounts : "serviceAccount:${id}"]
}

resource "yandex_container_registry_iam_binding" "pull" {
  registry_id = yandex_container_registry.notes.id
  role        = "container-registry.images.puller"
  members     = local.runtime_members
}

resource "yandex_ydb_database_iam_binding" "runtime" {
  database_id = yandex_ydb_database_serverless.notes.id
  role        = "ydb.editor"
  members     = local.runtime_members
}
