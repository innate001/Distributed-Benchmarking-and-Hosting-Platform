#!/bin/bash

# 1. Wait for TimescaleDB to become healthy
until docker exec iicpc-postgres pg_isready -U iicpc; do
    echo "Waiting for TimescaleDB..."
    sleep 2
done
echo "✔ TimescaleDB is ready!"

# 2. Verify TimescaleDB initialization tables are loaded
docker exec iicpc-postgres psql -U iicpc -d iicpc -t -c "SELECT table_name FROM information_schema.tables WHERE table_schema='public'"

# 3. Connect MinIO client and create the 'submissions' bucket
until docker exec iicpc-minio mc alias set myminio http://localhost:9000 minio_admin minio_secret; do
    echo "Waiting for MinIO..."
    sleep 2
done
docker exec iicpc-minio mc mb myminio/submissions || echo "Bucket submissions already exists."
echo "✔ MinIO is ready!"

# 4. Verify Redis connection
docker exec iicpc-redis redis-cli ping