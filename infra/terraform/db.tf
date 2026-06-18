resource "aws_db_subnet_group" "db_subnets" {
  name       = "quantcraft-db-subnet-group"
  subnet_ids = module.vpc.private_subnets

  tags = {
    Environment = var.environment
  }
}

resource "aws_security_group" "db_sg" {
  name        = "quantcraft-db-sg"
  description = "Access control rules for RDS TimescaleDB instance"
  vpc_id      = module.vpc.vpc_id

  ingress {
    description = "Allow Postgres access from within cluster nodes"
    from_port   = 5432
    to_port     = 5432
    protocol    = "tcp"
    cidr_blocks = [var.vpc_cidr]
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }

  tags = {
    Environment = var.environment
  }
}

resource "aws_db_instance" "timescaledb" {
  identifier             = "quantcraft-timescaledb"
  allocated_storage      = 200 # TimescaleDB telemetry chunks need large IOPS and space
  max_allocated_storage  = 1000
  engine                 = "postgres"
  engine_version         = "16" # Matching pg16 local dev version
  instance_class         = var.db_instance_class
  db_name                = var.db_name
  username               = var.db_user
  password               = "vault_secret_password_here" # In production, pull from secret manager / KMS
  db_subnet_group_name   = aws_db_subnet_group.db_subnets.name
  vpc_security_group_ids = [aws_security_group.db_sg.id]
  skip_final_snapshot    = true
  multi_az               = true

  tags = {
    Environment = var.environment
    Service     = "TimescaleDB"
  }
}
