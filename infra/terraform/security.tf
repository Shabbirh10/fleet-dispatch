resource "aws_security_group" "alb" {
  name        = "${local.name}-alb"
  description = "Public ingress to the Waypoint API load balancer"
  vpc_id      = aws_vpc.this.id

  ingress {
    description = "HTTP from approved networks"
    from_port   = 80
    to_port     = 80
    protocol    = "tcp"
    cidr_blocks = var.alb_ingress_cidrs
  }

  ingress {
    description = "HTTPS from approved networks"
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = var.alb_ingress_cidrs
  }

  egress {
    description     = "Forward to API tasks"
    from_port       = 8080
    to_port         = 8080
    protocol        = "tcp"
    security_groups = [aws_security_group.app.id]
  }

  tags = merge(local.tags, { Name = "${local.name}-alb" })
}

resource "aws_security_group" "app" {
  name        = "${local.name}-app"
  description = "ECS API and worker tasks"
  vpc_id      = aws_vpc.this.id

  # Tasks need ECR, CloudWatch Logs, Secrets Manager, and NAT egress.
  egress {
    description = "Outbound AWS and internet access through NAT"
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }

  tags = merge(local.tags, { Name = "${local.name}-app" })
}

# Keep the ALB->app ingress rule out of both security groups so Terraform does
# not create a cycle between the two group resources.
resource "aws_security_group_rule" "app_from_alb" {
  type                     = "ingress"
  description              = "API traffic from the load balancer"
  security_group_id        = aws_security_group.app.id
  source_security_group_id = aws_security_group.alb.id
  from_port                = 8080
  to_port                  = 8080
  protocol                 = "tcp"
}

resource "aws_security_group" "data" {
  name        = "${local.name}-data"
  description = "RDS PostgreSQL and ElastiCache Redis"
  vpc_id      = aws_vpc.this.id

  ingress {
    description     = "PostgreSQL from application tasks"
    from_port       = 5432
    to_port         = 5432
    protocol        = "tcp"
    security_groups = [aws_security_group.app.id]
  }

  ingress {
    description     = "Redis from application tasks"
    from_port       = 6379
    to_port         = 6379
    protocol        = "tcp"
    security_groups = [aws_security_group.app.id]
  }

  tags = merge(local.tags, { Name = "${local.name}-data" })
}
