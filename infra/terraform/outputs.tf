output "eks_cluster_name" {
  value       = module.eks.cluster_name
  description = "EKS Cluster unique identifier"
}

output "eks_cluster_endpoint" {
  value       = module.eks.cluster_endpoint
  description = "EKS Cluster API endpoint"
}

output "db_host" {
  value       = aws_db_instance.timescaledb.address
  description = "RDS Postgres/TimescaleDB endpoint host address"
}

output "redis_endpoint" {
  value       = aws_elasticache_replication_group.redis.primary_endpoint_address
  description = "ElastiCache Redis primary endpoint"
}

output "s3_bucket_name" {
  value       = aws_s3_bucket.binary_storage.bucket
  description = "MinIO/S3 compatible submission binaries bucket"
}
