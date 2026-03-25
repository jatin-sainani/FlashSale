module "network" {
  source       = "./modules/network"
  project_name = var.project_name
}

module "api_ecr" {
  source          = "./modules/ecr"
  repository_name = var.api_repository_name
}

module "worker_ecr" {
  source          = "./modules/ecr"
  repository_name = var.worker_repository_name
}

module "api_logs" {
  source            = "./modules/logging"
  name              = "/ecs/${var.project_name}-api"
  retention_in_days = var.log_retention_days
}

module "worker_logs" {
  source            = "./modules/logging"
  name              = "/ecs/${var.project_name}-worker"
  retention_in_days = var.log_retention_days
}

module "lambda_logs" {
  source            = "./modules/logging"
  name              = "/aws/lambda/${var.project_name}-lambda"
  retention_in_days = var.log_retention_days
}

resource "aws_ecs_cluster" "this" {
  name = "${var.project_name}-cluster"
}

resource "aws_security_group" "alb" {
  name        = "${var.project_name}-alb-sg"
  description = "ALB ingress"
  vpc_id      = module.network.vpc_id

  ingress {
    from_port   = 80
    to_port     = 80
    protocol    = "tcp"
    cidr_blocks = var.alb_ingress_cidr_blocks
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_security_group" "api_service" {
  name        = "${var.project_name}-api-sg"
  description = "API ECS tasks"
  vpc_id      = module.network.vpc_id

  ingress {
    from_port       = var.container_port
    to_port         = var.container_port
    protocol        = "tcp"
    security_groups = [aws_security_group.alb.id]
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_security_group" "worker_service" {
  name        = "${var.project_name}-worker-sg"
  description = "Worker ECS tasks"
  vpc_id      = module.network.vpc_id

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_lb" "api" {
  name               = "${var.project_name}-alb"
  internal           = false
  load_balancer_type = "application"
  security_groups    = [aws_security_group.alb.id]
  subnets            = module.network.public_subnet_ids
}

resource "aws_lb_target_group" "api" {
  name        = "${var.project_name}-tg"
  port        = var.container_port
  protocol    = "HTTP"
  target_type = "ip"
  vpc_id      = module.network.vpc_id

  health_check {
    path    = "/health"
    matcher = "200"
  }
}

resource "aws_lb_listener" "api_http" {
  load_balancer_arn = aws_lb.api.arn
  port              = 80
  protocol          = "HTTP"

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.api.arn
  }
}

resource "aws_sns_topic" "order_processing" {
  name = "order-processing-events"
}

resource "aws_sqs_queue" "order_processing" {
  name                       = "order-processing-queue"
  visibility_timeout_seconds = 30
  message_retention_seconds  = 345600
  receive_wait_time_seconds  = 20
}

data "aws_iam_policy_document" "sqs_policy" {
  statement {
    sid     = "AllowSnsPublish"
    effect  = "Allow"
    actions = ["sqs:SendMessage"]
    resources = [
      aws_sqs_queue.order_processing.arn
    ]

    principals {
      type        = "Service"
      identifiers = ["sns.amazonaws.com"]
    }

    condition {
      test     = "ArnEquals"
      variable = "aws:SourceArn"
      values   = [aws_sns_topic.order_processing.arn]
    }
  }
}

resource "aws_sqs_queue_policy" "order_processing" {
  queue_url = aws_sqs_queue.order_processing.id
  policy    = data.aws_iam_policy_document.sqs_policy.json
}

resource "aws_sns_topic_subscription" "order_processing_sqs" {
  topic_arn = aws_sns_topic.order_processing.arn
  protocol  = "sqs"
  endpoint  = aws_sqs_queue.order_processing.arn
}

data "aws_iam_role" "lab_role" {
  name = "LabRole"
}

resource "docker_image" "api" {
  name = "${module.api_ecr.repository_url}:latest"

  build {
    context = "../src"
  }
}

resource "docker_registry_image" "api" {
  name = docker_image.api.name
}

resource "docker_image" "worker" {
  name = "${module.worker_ecr.repository_url}:latest"

  build {
    context = "../src"
  }
}

resource "docker_registry_image" "worker" {
  name = docker_image.worker.name
}

module "api_service" {
  source             = "./modules/ecs_service"
  name               = "${var.project_name}-api"
  cluster_id         = aws_ecs_cluster.this.id
  image              = docker_image.api.name
  cpu                = var.task_cpu
  memory             = var.task_memory
  execution_role_arn = data.aws_iam_role.lab_role.arn
  task_role_arn      = data.aws_iam_role.lab_role.arn
  environment = {
    APP_MODE                = "api"
    AWS_REGION              = var.aws_region
    PAYMENT_DELAY_SECONDS   = tostring(var.payment_delay_seconds)
    PORT                    = tostring(var.container_port)
    SNS_TOPIC_ARN           = aws_sns_topic.order_processing.arn
    SYNC_PROCESSOR_CAPACITY = tostring(var.sync_processor_capacity)
  }
  log_group_name     = module.api_logs.log_group_name
  region             = var.aws_region
  subnet_ids         = module.network.private_subnet_ids
  security_group_ids = [aws_security_group.api_service.id]
  desired_count      = var.api_desired_count
  attach_to_lb       = true
  target_group_arn   = aws_lb_target_group.api.arn
  container_port     = var.container_port

  depends_on = [aws_lb_listener.api_http, docker_registry_image.api]
}

module "worker_service" {
  source             = "./modules/ecs_service"
  name               = "${var.project_name}-worker"
  cluster_id         = aws_ecs_cluster.this.id
  image              = docker_image.worker.name
  cpu                = var.task_cpu
  memory             = var.task_memory
  execution_role_arn = data.aws_iam_role.lab_role.arn
  task_role_arn      = data.aws_iam_role.lab_role.arn
  environment = {
    APP_MODE                = "worker"
    AWS_REGION              = var.aws_region
    PAYMENT_DELAY_SECONDS   = tostring(var.payment_delay_seconds)
    SQS_QUEUE_URL           = aws_sqs_queue.order_processing.id
    SYNC_PROCESSOR_CAPACITY = tostring(var.worker_goroutines)
    WORKER_GOROUTINES       = tostring(var.worker_goroutines)
  }
  log_group_name     = module.worker_logs.log_group_name
  region             = var.aws_region
  subnet_ids         = module.network.private_subnet_ids
  security_group_ids = [aws_security_group.worker_service.id]
  desired_count      = var.worker_desired_count
  attach_to_lb       = false
  container_port     = var.container_port

  depends_on = [docker_registry_image.worker]
}

resource "aws_lambda_function" "order_processor" {
  count                          = var.enable_lambda ? 1 : 0
  function_name                  = "${var.project_name}-lambda"
  filename                       = var.lambda_package_file
  source_code_hash               = filebase64sha256(var.lambda_package_file)
  role                           = data.aws_iam_role.lab_role.arn
  runtime                        = "provided.al2"
  handler                        = "bootstrap"
  memory_size                    = 512
  timeout                        = 30
  reserved_concurrent_executions = var.lambda_reserved_concurrency

  environment {
    variables = {
      APP_MODE                = "lambda"
      PAYMENT_DELAY_SECONDS   = tostring(var.payment_delay_seconds)
      SYNC_PROCESSOR_CAPACITY = "1"
    }
  }

  depends_on = [module.lambda_logs]
}

resource "aws_sns_topic_subscription" "order_processing_lambda" {
  count     = var.enable_lambda ? 1 : 0
  topic_arn = aws_sns_topic.order_processing.arn
  protocol  = "lambda"
  endpoint  = aws_lambda_function.order_processor[0].arn
}

resource "aws_lambda_permission" "allow_sns" {
  count         = var.enable_lambda ? 1 : 0
  statement_id  = "AllowExecutionFromSNS"
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.order_processor[0].function_name
  principal     = "sns.amazonaws.com"
  source_arn    = aws_sns_topic.order_processing.arn
}
