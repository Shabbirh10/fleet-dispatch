locals {
  name     = lower(replace("${var.project}-${var.environment}", "_", "-"))
  az_count = min(var.availability_zone_count, length(data.aws_availability_zones.available.names))
  azs      = slice(data.aws_availability_zones.available.names, 0, local.az_count)

  tags = merge(
    {
      Project     = var.project
      Environment = var.environment
      ManagedBy   = "terraform"
      Service     = "waypoint"
    },
    var.tags,
  )

  public_subnet_cidrs = [for index in range(local.az_count) : cidrsubnet(var.vpc_cidr, 8, index)]
  app_subnet_cidrs    = [for index in range(local.az_count) : cidrsubnet(var.vpc_cidr, 8, index + 10)]
  data_subnet_cidrs   = [for index in range(local.az_count) : cidrsubnet(var.vpc_cidr, 8, index + 20)]

  nat_count = var.single_nat_gateway ? 1 : local.az_count

  api_url = var.certificate_arn == "" ? "http://${aws_lb.this.dns_name}" : "https://${aws_lb.this.dns_name}"
}
