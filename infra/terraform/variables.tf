variable "aws_region" {
  type        = string
  description = "Target AWS Region"
  default     = "us-east-1"
}

variable "environment" {
  type        = string
  description = "Target environment scope (dev, staging, prod)"
  default     = "production"
}

variable "cluster_name" {
  type        = string
  description = "EKS Cluster Name"
  default     = "quantcraft-prod-cluster"
}

variable "vpc_cidr" {
  type        = string
  description = "Base VPC CIDR block"
  default     = "10.0.0.0/16"
}

variable "db_instance_class" {
  type        = string
  description = "RDS DB Instance Type"
  default     = "db.r6g.xlarge"
}

variable "db_name" {
  type        = string
  description = "Target Database Name"
  default     = "iicpc"
}

variable "db_user" {
  type        = string
  description = "Target DB Username"
  default     = "quant_admin"
}

variable "redis_node_type" {
  type        = string
  description = "ElastiCache Redis node type"
  default     = "cache.m6g.xlarge"
}

variable "redis_num_cache_nodes" {
  type        = number
  description = "Number of cache nodes"
  default     = 3
}
