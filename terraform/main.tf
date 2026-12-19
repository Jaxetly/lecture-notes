terraform {
  required_version = ">= 1.6, < 2.0"
  required_providers {
    yandex = {
      source  = "yandex-cloud/yandex"
      version = "0.238.0"
    }
  }
}

variable "cloud_id" { type = string }
variable "folder_id" { type = string }
variable "prefix" {
  type    = string
  default = "vvot05"
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{0,20}[a-z0-9]$", var.prefix))
    error_message = "Префикс должен содержать от 2 до 22 символов и начинаться с латинской буквы."
  }
}

provider "yandex" {
  cloud_id  = var.cloud_id
  folder_id = var.folder_id
  zone      = "ru-central1-d"
}

resource "yandex_storage_bucket" "notes" {
  bucket    = "${var.prefix}-notes-${var.folder_id}"
  folder_id = var.folder_id

  # Резервная очистка на случай прерывания обработки. PDF хранятся отдельно.
  lifecycle_rule {
    id      = "${var.prefix}-temporary"
    enabled = true
    filter { prefix = "tmp/" }
    expiration { days = 1 }
    abort_incomplete_multipart_upload_days = 1
  }

  anonymous_access_flags {
    read        = false
    list        = false
    config_read = false
  }
}

resource "yandex_iam_service_account" "worker" {
  name      = "${var.prefix}-worker"
  folder_id = var.folder_id
}

resource "yandex_storage_bucket_iam_binding" "worker" {
  bucket  = yandex_storage_bucket.notes.bucket
  role    = "storage.editor"
  members = ["serviceAccount:${yandex_iam_service_account.worker.id}"]
}

# Политика применяется после проверки IAM. Сохраняем существующие права
# остальных субъектов, а для web оставляем только чтение готовых документов.
resource "yandex_storage_bucket_policy" "notes" {
  bucket = yandex_storage_bucket.notes.bucket
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect       = "Allow"
        NotPrincipal = { CanonicalUser = yandex_iam_service_account.app["web"].id }
        Action       = "s3:*"
        Resource     = ["arn:aws:s3:::${yandex_storage_bucket.notes.bucket}", "arn:aws:s3:::${yandex_storage_bucket.notes.bucket}/*"]
      },
      {
        Effect    = "Allow"
        Principal = { CanonicalUser = yandex_iam_service_account.app["web"].id }
        Action    = "s3:GetObject"
        Resource  = "arn:aws:s3:::${yandex_storage_bucket.notes.bucket}/pdf/*"
      }
    ]
  })
}

resource "yandex_storage_bucket_iam_binding" "web" {
  bucket     = yandex_storage_bucket.notes.bucket
  role       = "storage.viewer"
  members    = ["serviceAccount:${yandex_iam_service_account.app["web"].id}"]
  depends_on = [yandex_storage_bucket_policy.notes]
}

resource "yandex_resourcemanager_folder_iam_member" "worker" {
  for_each  = toset(["ai.speechkit-stt.user", "ai.languageModels.user"])
  folder_id = var.folder_id
  role      = each.key
  member    = "serviceAccount:${yandex_iam_service_account.worker.id}"
}

output "bucket_name" { value = yandex_storage_bucket.notes.bucket }
output "worker_id" { value = yandex_iam_service_account.worker.id }
output "folder_id" { value = var.folder_id }
