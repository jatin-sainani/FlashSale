output "alb_dns_name" {
  value       = aws_lb.api.dns_name
  description = "ALB DNS name for the API service"
}

output "sns_topic_arn" {
  value       = aws_sns_topic.order_processing.arn
  description = "SNS topic used for order events"
}

output "sqs_queue_url" {
  value       = aws_sqs_queue.order_processing.id
  description = "SQS queue URL used by the worker"
}

output "sqs_queue_arn" {
  value       = aws_sqs_queue.order_processing.arn
  description = "SQS queue ARN used by the worker"
}

output "lambda_function_name" {
  value       = var.enable_lambda ? aws_lambda_function.order_processor[0].function_name : null
  description = "Lambda function subscribed to order SNS events"
}
