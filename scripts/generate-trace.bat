@echo off
echo ====================================================
echo         Generating Deterministic Order Trace
echo ====================================================

docker run --rm --network=infra_default ^
  -v c:\Users\Ido69\OneDrive\Desktop\iicpc\services\trace-generator:/app ^
  -v c:\Users\Ido69\OneDrive\Desktop\iicpc\docs\load-profiles:/docs/load-profiles ^
  -w /app ^
  golang:1.21 go run main.go --redis iicpc-redis:6379 --out /docs/load-profiles

if %ERRORLEVEL% neq 0 (
    echo Error: Failed to generate trace.
    exit /b %ERRORLEVEL%
)

echo ✔ Trace generation and upload to Redis complete!
