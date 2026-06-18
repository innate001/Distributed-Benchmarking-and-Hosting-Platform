@echo off
echo ====================================================
echo         Running Pre-Compute Matching Engine
echo ====================================================

docker run --rm --network=infra_default ^
  -v c:\Users\Ido69\OneDrive\Desktop\iicpc\services\validator:/app ^
  -v c:\Users\Ido69\OneDrive\Desktop\iicpc\docs\load-profiles:/app/docs/load-profiles ^
  -w /app ^
  golang:1.21 go run cmd/precompute/main.go --trace standard --trace-dir docs/load-profiles --db "postgres://iicpc:iicpc_secret@iicpc-postgres:5432/iicpc?sslmode=disable"

if %ERRORLEVEL% neq 0 (
    echo Error: Failed to run precompute.
    exit /b %ERRORLEVEL%
)

echo ✔ Pre-computation cached successfully in PostgreSQL expected_fills table!
