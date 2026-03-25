variable "aws_region" {
  type    = string
  default = "us-east-1"
}

variable "project_name" {
  type    = string
  default = "flash-sale"
}

variable "container_port" {
  type    = number
  default = 8080
}

variable "api_desired_count" {
  type    = number
  default = 1
}

variable "worker_desired_count" {
  type    = number
  default = 1
}

variable "task_cpu" {
  type    = number
  default = 256
}

variable "task_memory" {
  type    = number
  default = 512
}

variable "payment_delay_seconds" {
  type    = number
  default = 3
}

variable "sync_processor_capacity" {
  type    = number
  default = 15
}

variable "worker_goroutines" {
  type    = number
  default = 1
}

variable "api_repository_name" {
  type    = string
  default = "flash-sale-api"
}

variable "worker_repository_name" {
  type    = string
  default = "flash-sale-worker"
}

variable "log_retention_days" {
  type    = number
  default = 7
}

variable "alb_ingress_cidr_blocks" {
  type    = list(string)
  default = ["0.0.0.0/0"]
}

variable "lambda_package_file" {
  type    = string
  default = "../lambda/bootstrap.zip"
}

variable "lambda_reserved_concurrency" {
  type    = number
  default = 2
}

variable "enable_lambda" {
  type    = bool
  default = true
}
