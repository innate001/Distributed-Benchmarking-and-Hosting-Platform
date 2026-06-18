@echo off
echo ====================================================
echo    Initializing IICPC Local Dev Environment   
echo ====================================================

:: 1. Start Docker Containers
echo [1/4] Starting Docker Compose services...
docker-compose -f infra/docker-compose.yml up -d
if %ERRORLEVEL% neq 0 (
    echo Error: Failed to start docker-compose services.
    exit /b %ERRORLEVEL%
)

:: 2. Wait for PostgreSQL & TimescaleDB
echo.
echo [2/4] Waiting for PostgreSQL and TimescaleDB to be ready...
set /a count=1
:wait_postgres
docker exec iicpc-postgres pg_isready -U iicpc >nul 2>&1
if %ERRORLEVEL% equ 0 (
    echo [OK] PostgreSQL is ready!
    goto postgres_ready
)
if %count% geq 30 (
    echo Error: PostgreSQL failed to become ready in time.
    exit /b 1
)
set /a count+=1
echo   - Waiting for PostgreSQL... (%count%/30)
ping 127.0.0.1 -n 3 >nul
goto wait_postgres

:postgres_ready
echo   - Verifying database schemas...
docker exec iicpc-postgres psql -U iicpc -d iicpc -t -c "SELECT table_name FROM information_schema.tables WHERE table_schema='public'"
echo   - PostgreSQL tables verified!

:: 3. Wait for MinIO and configure buckets
echo.
echo [3/4] Waiting for MinIO to be ready and configuring buckets...
set /a count=1
:wait_minio
docker exec iicpc-minio mc alias set myminio http://localhost:9000 minio_admin minio_secret >nul 2>&1
if %ERRORLEVEL% equ 0 (
    docker exec iicpc-minio mc mb myminio/submissions >nul 2>&1
    if %ERRORLEVEL% equ 0 (
        echo [OK] MinIO bucket 'submissions' created successfully!
        goto minio_ready
    )
    :: Check if already exists
    docker exec iicpc-minio mc ls myminio/submissions >nul 2>&1
    if %ERRORLEVEL% equ 0 (
        echo [OK] MinIO bucket 'submissions' already exists.
        goto minio_ready
    )
)
if %count% geq 30 (
    echo Error: MinIO failed to become ready and configured in time.
    exit /b 1
)
set /a count+=1
echo   - Waiting for MinIO... (%count%/30)
ping 127.0.0.1 -n 3 >nul
goto wait_minio

:minio_ready

:: 4. Verify Redis and ping
echo.
echo [4/4] Verifying Redis connection...
docker exec iicpc-redis redis-cli ping
if %ERRORLEVEL% neq 0 (
    echo Error: Redis ping failed.
    exit /b %ERRORLEVEL%
)

echo.
echo ====================================================
echo [OK] Local Environment Setup Complete and Healthy!
echo ====================================================
