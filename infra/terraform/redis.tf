resource "aws_elasticache_subnet_group" "redis_subnets" {
  name       = "quantcraft-redis-subnet-group"
  subnet_ids = module.vpc.private_subnets
}

resource "aws_security_group" "redis_sg" {
  name        = "quantcraft-redis-sg"
  description = "Access control rules for Redis cluster"
  vpc_id      = module.vpc.vpc_id

  ingress {
    description = "Allow Redis traffic from VPC"
    from_port   = 6379
    to_port     = 6379
    protocol    = "tcp"
    cidr_blocks = [var.vpc_cidr]
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_elasticache_replication_group" "redis" {
  replication_group_id        = "quantcraft-redis-group"
  description                 = "QuantCraft high-speed Redis cluster for stream pipeline and sorted rank sets"
  node_type                   = var.redis_node_type
  num_cache_clusters          = var.redis_num_cache_nodes
  port                        = 6379
  subnet_group_name           = aws_elasticache_subnet_group.redis_subnets.name
  security_group_ids          = [aws_security_group.redis_sg.id]
  automatic_failover_enabled  = true
  multi_az_enabled            = true
  engine                      = "redis"
  engine_version              = "7.0"

  parameter_group_name = "default.redis7"

  tags = {
    Environment = var.environment
  }
}
