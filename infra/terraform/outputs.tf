output "api_url" {
  description = "Public base URL for the API and WebSocket dashboard."
  value       = local.api_url
}

output "alb_dns_name" {
  description = "DNS name of the public application load balancer."
  value       = aws_lb.this.dns_name
}

output "ecr_repository_url" {
  description = "ECR repository to push the Waypoint API image to."
  value       = aws_ecr_repository.api.repository_url
}

output "ecs_cluster_name" {
  description = "ECS cluster name."
  value       = aws_ecs_cluster.this.name
}

output "api_service_name" {
  description = "ECS service name for the API."
  value       = aws_ecs_service.api.name
}

output "worker_service_name" {
  description = "ECS service name for the worker."
  value       = aws_ecs_service.worker.name
}

output "migrate_task_definition_arn" {
  description = "Task definition ARN to run migrations as a one-off ECS task."
  value       = aws_ecs_task_definition.migrate.arn
}

output "migrate_task_network" {
  description = "Subnets and security group for a one-off migrate task run."
  value = {
    subnets         = aws_subnet.app[*].id
    security_groups = [aws_security_group.app.id]
  }
}

output "rds_endpoint" {
  description = "RDS PostgreSQL endpoint (host:port). The password is in a managed secret."
  value       = aws_db_instance.this.endpoint
  sensitive   = true
}

output "rds_master_secret_arn" {
  description = "ARN of the RDS-managed master user secret."
  value       = aws_db_instance.this.master_user_secret[0].secret_arn
  sensitive   = true
}

output "redis_primary_endpoint" {
  description = "ElastiCache Redis primary endpoint."
  value       = aws_elasticache_replication_group.this.primary_endpoint_address
  sensitive   = true
}

output "app_secret_arn" {
  description = "Secrets Manager ARN containing JWT_SECRET and BOOTSTRAP_TOKEN."
  value       = aws_secretsmanager_secret.app.arn
  sensitive   = true
}

output "redis_auth_secret_arn" {
  description = "Secrets Manager ARN containing the Redis AUTH token."
  value       = aws_secretsmanager_secret.redis_auth.arn
  sensitive   = true
}

output "alarm_topic_arn" {
  description = "SNS topic that receives operational alarms."
  value       = aws_sns_topic.alarms.arn
}

output "aws_region" {
  description = "Deployed AWS region."
  value       = var.aws_region
}

output "dashboard_build_arg" {
  description = "Value to pass as NEXT_PUBLIC_API_URL when building the dashboard."
  value       = local.api_url
}
