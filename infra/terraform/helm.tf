resource "helm_release" "quantcraft" {
  name             = "quantcraft-platform"
  repository       = "https://charts.quantcraft.io" # In deployment, point to ChartMuseum or git repository
  chart            = "quantcraft"
  namespace        = "quantcraft"
  create_namespace = true

  set {
    name  = "global.environment"
    value = var.environment
  }

  set {
    name  = "database.host"
    value = aws_db_instance.timescaledb.address
  }

  set {
    name  = "database.port"
    value = "5432"
  }

  set {
    name  = "database.dbName"
    value = var.db_name
  }

  set {
    name  = "redis.addr"
    value = "${aws_elasticache_replication_group.redis.primary_endpoint_address}:6379"
  }

  set {
    name  = "minio.endpoint"
    value = aws_s3_bucket.binary_storage.bucket_regional_domain_name
  }

  set {
    name  = "minio.bucket"
    value = aws_s3_bucket.binary_storage.bucket
  }

  depends_on = [
    module.eks,
    aws_db_instance.timescaledb,
    aws_elasticache_replication_group.redis
  ]
}
