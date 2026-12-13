resource "random_password" "jwt" {
  length  = 64
  special = false
}

resource "random_password" "bootstrap" {
  length  = 40
  special = false
}

resource "random_password" "redis_auth" {
  length  = 48
  special = false
}

resource "aws_secretsmanager_secret" "app" {
  name                    = "${local.name}/app"
  description             = "Waypoint JWT signing key and tenant bootstrap token"
  recovery_window_in_days = var.secret_recovery_window_days

  tags = merge(local.tags, { Name = "${local.name}-app-secret" })
}

resource "aws_secretsmanager_secret_version" "app" {
  secret_id = aws_secretsmanager_secret.app.id
  secret_string = jsonencode({
    JWT_SECRET      = random_password.jwt.result
    BOOTSTRAP_TOKEN = random_password.bootstrap.result
  })
}

resource "aws_secretsmanager_secret" "redis_auth" {
  name                    = "${local.name}/redis-auth"
  description             = "ElastiCache Redis AUTH token"
  recovery_window_in_days = var.secret_recovery_window_days

  tags = merge(local.tags, { Name = "${local.name}-redis-auth" })
}

resource "aws_secretsmanager_secret_version" "redis_auth" {
  secret_id     = aws_secretsmanager_secret.redis_auth.id
  secret_string = random_password.redis_auth.result
}
