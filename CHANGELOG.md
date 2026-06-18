# Changelog

All notable changes to the **QuantCraft Distributed Trading & Benchmarking Platform** will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [1.0.0] - 2026-05-22

### Added
- **Milestone 4: Cloud Hardening & Submission Readiness**
  - **Infrastructure as Code (IaC):** Modular Terraform configs (`infra/terraform/`) provisioning managed AWS VPCs, high-compute auto-scaling EKS Spot node groups (`c6i.2xlarge`), secure RDS PostgreSQL instances with TimescaleDB, Amazon ElastiCache Redis replication groups, and encrypted S3 bucket storage.
  - **Kubernetes Helm Charts:** Orchestrated a clean, multi-namespace chart (`infra/helm/quantcraft/`) supporting high-availability statefulsets (Postgres, Redis, MinIO), decoupled Go microservice deployments, liveness/readiness probes, automated cluster resource requests/limits, Ingress nginx proxies, and secure sandboxing rules blocking container network egress.
  - **Active Chaos Testing:** Designed a robust Go testing harness (`testing/chaos/chaos_runner.go`) simulating real-world container crashes, simulated network packet delays, database connection losses, and verifying time-series metric persistence and sorted ranking consistency.
  - **Scraping & Monitoring Metrics:** Engineered Prometheus alerting rule specifications (`infra/k8s/prometheus-alerts.yaml`) and a fully populated, premium Grafana dashboard schema (`infra/k8s/grafana-dashboard.json`) mapping real-time latency, throughput, and memory metrics.
  - **Platform Blueprints & ADRs:** Added a comprehensive architectural design document (`docs/architecture.md`) detailing the end-to-end telemetry pipeline and container sandbox lifecycles, and published four new high-density Architectural Decision Records (`docs/decisions/002-005`) explaining trace, storage, isolation, and message queue choices.

- **Milestone 3: End-to-End Submission & Pipeline Scoring**
  - **Submission API Gateway (`services/api`):** Go endpoint accepting binary uploads, validating Linux ELF headers, checking file sizes, and storing objects in MinIO while pushing notifications onto Redis channels.
  - **Sandbox Scheduler (`services/scheduler`):** Dynamic daemon processing queued submissions by spawning unprivileged, network-isolated Docker containers, executing health watchdogs, and running standard load bot profiles.
  - **Correctness Validator (`services/validator`):** Go checker comparing raw contestant execution report fills against expected offline matching outputs, writing strict correctness percentage grades.
  - **Composite Scoring (`services/scoring`):** Unified scoring service combining latency ratios, throughput benchmarks, and correctness percentages into final grades and rankings.

- **Milestone 2: WebSocket Streaming & Cybernetic Visual SPA**
  - **WebSocket Push Server (`services/leaderboard`):** Multiplexed server subscribing to Redis updates and broadcasting leaderboard frames directly to React dashboard clients.
  - **Premium Obsidian Dashboard UI (`services/frontend`):** Ultra-premium Awwwards-grade quant terminal page layouts featuring Midnight Obsidian backdrops, animated glowing ambient auroras, skeuomorphic tactical mechanical keys, physical LED indicator nodes, curved CRT retro telemetry logs, specular double-beveled glass cards, lag-physics cursor followers, and infinite Bloomberg-style asset tickers.

- **Milestone 1: Bots, Matching & Storage Core**
  - **Matching & Pre-Compute Validator (`services/validator`):** Designed high-performance orderbooks (Price-Time Priority) supporting LIMIT, MARKET, and CANCEL matching operations.
  - **High-Velocity Load Generator (`services/load-generator`):** Multi-threaded bot fleet popping pre-buffered deterministic transaction trace sets from Redis lists and firingWebSocket order streams under nanosecond timing checks.
  - **Relational & Ephemeral Storage Base:** Configured core Docker Compose services running PostgreSQL with TimescaleDB time-series extensions, Redis Streams telemetry pipes, and local MinIO storage.
