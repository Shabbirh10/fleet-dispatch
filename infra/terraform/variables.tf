variable "project" {
  description = "Short project name used as a prefix for AWS resources."
  type        = string
  default     = "waypoint"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,20}$", var.project))
    error_message = "project must be 2-21 lowercase letters, digits, or hyphens and start with a letter."
  }
}

variable "environment" {
  description = "Deployment environment (for example production or staging)."
  type        = string
  default     = "production"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,20}$", var.environment))
    error_message = "environment must be 2-21 lowercase letters, digits, or hyphens and start with a letter."
  }
}

variable "aws_region" {
  description = "AWS region for the stack."
  type        = string
  default     = "us-east-1"
}

variable "availability_zone_count" {
  description = "Number of AZs to spread subnets across. Use at least 2 for Multi-AZ data stores."
  type        = number
  default     = 3

  validation {
    condition     = var.availability_zone_count >= 2 && var.availability_zone_count <= 6
    error_message = "availability_zone_count must be between 2 and 6."
  }
}

variable "vpc_cidr" {
  description = "CIDR block for the VPC."
  type        = string
  default     = "10.40.0.0/16"
}

variable "single_nat_gateway" {
  description = "Use one NAT gateway (cheaper, single AZ) instead of one per AZ."
  type        = bool
  default     = false
}

variable "alb_ingress_cidrs" {
  description = "CIDRs allowed to reach the public load balancer."
  type        = list(string)
  default     = ["0.0.0.0/0"]
}

variable "certificate_arn" {
  description = "Optional ACM certificate ARN. When set, HTTP redirects to HTTPS."
  type        = string
  default     = ""
}

variable "dashboard_origin" {
  description = "Origin allowed by the API CORS policy (the deployed dashboard URL)."
  type        = string
  default     = "http://localhost:3000"
}

variable "log_level" {
  description = "API and worker log level."
  type        = string
  default     = "info"
}

variable "image_tag" {
  description = "Container image tag deployed from the ECR repository."
  type        = string
  default     = "latest"
}

variable "api_cpu" {
  description = "Fargate CPU units for each API task."
  type        = number
  default     = 512
}

variable "api_memory" {
  description = "Fargate memory (MiB) for each API task."
  type        = number
  default     = 1024
}

variable "api_desired_count" {
  description = "Initial API task count."
  type        = number
  default     = 2
}

variable "api_min_count" {
  description = "Minimum API tasks for autoscaling."
  type        = number
  default     = 2
}

variable "api_max_count" {
  description = "Maximum API tasks for autoscaling."
  type        = number
  default     = 10
}

variable "worker_cpu" {
  description = "Fargate CPU units for each worker task."
  type        = number
  default     = 512
}

variable "worker_memory" {
  description = "Fargate memory (MiB) for each worker task."
  type        = number
  default     = 1024
}

variable "worker_desired_count" {
  description = "Initial worker task count."
  type        = number
  default     = 1
}

variable "worker_min_count" {
  description = "Minimum worker tasks for autoscaling."
  type        = number
  default     = 1
}

variable "worker_max_count" {
  description = "Maximum worker tasks for autoscaling."
  type        = number
  default     = 4
}

variable "db_name" {
  description = "Initial PostgreSQL database name."
  type        = string
  default     = "waypoint"
}

variable "db_username" {
  description = "RDS master username. The password is managed by RDS in Secrets Manager."
  type        = string
  default     = "waypoint"
}

variable "db_instance_class" {
  description = "RDS instance class. PostGIS needs a little more memory than a plain database."
  type        = string
  default     = "db.t4g.medium"
}

variable "db_engine_version" {
  description = "PostgreSQL engine version. Pin a version available in your region."
  type        = string
  default     = "16.4"
}

variable "db_allocated_storage" {
  description = "Initial RDS storage in GiB."
  type        = number
  default     = 50
}

variable "db_max_allocated_storage" {
  description = "Maximum autoscaled RDS storage in GiB. Set equal to allocated_storage to disable."
  type        = number
  default     = 200
}

variable "db_multi_az" {
  description = "Run RDS in Multi-AZ mode."
  type        = bool
  default     = true
}

variable "db_backup_retention_days" {
  description = "RDS automated backup retention in days."
  type        = number
  default     = 7
}

variable "db_deletion_protection" {
  description = "Protect the database from accidental deletion."
  type        = bool
  default     = true
}

variable "db_skip_final_snapshot" {
  description = "Skip the final RDS snapshot on destroy (only for disposable environments)."
  type        = bool
  default     = false
}

variable "redis_node_type" {
  description = "ElastiCache node type."
  type        = string
  default     = "cache.t4g.small"
}

variable "redis_engine_version" {
  description = "ElastiCache Redis engine version."
  type        = string
  default     = "7.1"
}

variable "redis_num_cache_clusters" {
  description = "Redis cache clusters (1 for no failover, at least 2 for Multi-AZ)."
  type        = number
  default     = 2

  validation {
    condition     = var.redis_num_cache_clusters >= 1
    error_message = "redis_num_cache_clusters must be at least 1."
  }
}

variable "redis_snapshot_retention_days" {
  description = "Redis snapshot retention in days. Zero disables snapshots."
  type        = number
  default     = 1
}

variable "log_retention_days" {
  description = "CloudWatch log retention for API, worker, and migration logs."
  type        = number
  default     = 30
}

variable "secret_recovery_window_days" {
  description = "Secrets Manager recovery window for generated secrets."
  type        = number
  default     = 7
}

variable "alarm_email" {
  description = "Optional email address subscribed to the operations alarm topic."
  type        = string
  default     = ""
}

variable "alarm_5xx_threshold" {
  description = "Target 5xx responses per 5-minute period before alarming."
  type        = number
  default     = 10
}

variable "alarm_latency_p99_seconds" {
  description = "ALB p99 target response time threshold in seconds."
  type        = number
  default     = 1.5
}

variable "alarm_cpu_threshold" {
  description = "ECS CPU utilization percentage that triggers an alarm."
  type        = number
  default     = 80
}

variable "alarm_db_connections_threshold" {
  description = "RDS database connection count that triggers an alarm."
  type        = number
  default     = 150
}

variable "alarm_db_free_storage_bytes" {
  description = "RDS free storage alarm threshold in bytes."
  type        = number
  default     = 5368709120
}

variable "dispatch_radius_m" {
  description = "Nearest-driver search radius in meters."
  type        = number
  default     = 5000
}

variable "dispatch_max_candidates" {
  description = "Maximum candidate drivers considered per dispatch."
  type        = number
  default     = 25
}

variable "max_dispatch_attempts" {
  description = "Maximum background matching attempts for an order."
  type        = number
  default     = 10
}

variable "driver_stale_after" {
  description = "Heartbeat age after which a driver is evicted (Go duration)."
  type        = string
  default     = "90s"
}

variable "max_ping_age" {
  description = "Oldest accepted location ping age (Go duration)."
  type        = string
  default     = "120s"
}

variable "lock_ttl" {
  description = "Driver lock TTL (Go duration)."
  type        = string
  default     = "8s"
}

variable "default_rate_limit" {
  description = "Default per-tenant requests per minute."
  type        = number
  default     = 600
}

variable "plan_base_fare_cents" {
  description = "Base fare in US cents for quotes."
  type        = number
  default     = 250
}

variable "plan_per_km_cents" {
  description = "Per-kilometer rate in US cents for quotes."
  type        = number
  default     = 120
}

variable "plan_per_min_cents" {
  description = "Per-minute rate in US cents for quotes."
  type        = number
  default     = 25
}

variable "plan_per_dispatch_cents" {
  description = "Usage meter rate per dispatch in US cents."
  type        = number
  default     = 5
}

variable "plan_per_ping_cents" {
  description = "Usage meter rate per location ping in US cents."
  type        = number
  default     = 0
}

variable "tags" {
  description = "Additional tags applied to every resource."
  type        = map(string)
  default     = {}
}
