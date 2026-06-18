# Contestant Guide: API Specifications & Sandbox Environment

Welcome to the **IICPC Summer Hackathon 2026**. This guide outlines how to build, test, and submit your trading matching engine binary to the QuantCraft platform.

---

## 🚀 Sandbox Resource Constraints

When deployed, your submitted binary will execute inside a heavily restricted, unprivileged container sandbox. The following kernel control group boundaries are strictly enforced:

- **CPU Allotment:** 2.0 vCPU cores (hard limit).
- **Memory Allocation:** 4GB RAM. If your application exceeds 4GB, the kernel OOM killer will instantly terminate your process, failing the run.
- **Network Access:** **Strictly Blocked.** Outbound internet connections (TCP/UDP egress) are blocked. You cannot fetch dependencies, phone home, or query cloud metadata endpoints.
- **Storage Limits:** 100MB temporary tmpfs partition. Disk writes outside of `/tmp` are restricted.

---

## 🔌 Contestant API Requirements

To successfully pass the platform sandbox health watchdog, your binary must expose the following HTTP endpoints on the port supplied via the `--port` CLI flag:

### 1. Health Monitoring
* **Endpoint:** `GET /health`
* **Response Status:** `200 OK`
* **Response Payload:** `{"status": "healthy"}`

> [!IMPORTANT]
> The Sandbox Scheduler runs an active watchdog loop, pinging `GET /health` for up to 30 seconds after startup. If your program fails to respond within this window, the benchmark will immediately fail.

### 2. Live WebSocket Trading Order Stream
* **Endpoint:** `WS /ws/orders`
* **Protocol:** WebSocket (RFC 6455)
* **Description:** Your matching engine must accept persistent WebSocket connections from the Load Generator fleet bot. Incoming binary or text WebSocket frames will push JSON-encoded order structures, and you must instantly cross and reply with trade execution fill logs.

#### Incoming Order JSON Format:
```json
{
  "sequence_no": 0,
  "order_id": "ord_10254921",
  "type": "LIMIT",
  "side": "BUY",
  "price": 1005000,
  "quantity": 50
}
```
* **`sequence_no`:** Monotonically increasing integer (0, 1, 2, ...) identifying the event's position in the trace. Orders may arrive out of order across concurrent WebSocket connections; you **must** buffer incoming events and process them strictly in `sequence_no` order to match the reference execution. Do not process an event until all events with lower `sequence_no` have been processed.
* **Price representation:** All prices are represented as fixed-point 64-bit integers (`int64`), matching **Price × 10,000** to avoid floating-point drift.
* **Side:** Either `"BUY"` or `"SELL"`.
* **Type:** `"LIMIT"`, `"MARKET"`, or `"CANCEL"`.

#### Outgoing Fill Response Format:
For every transaction crossing, you must immediately return a structured fill message:
```json
{
  "order_id": "ord_10254921",
  "status": "FILLED",
  "fill_price": 1005000,
  "fill_qty": 50,
  "timestamp_ns": 1716301294000000000
}
```
* **Status:** `"FILLED"`, `"PARTIALLY_FILLED"`, or `"REJECTED"`.

---

## 🛠️ Local Compilation Guidelines

To ensure your binary runs correctly in our isolated unprivileged Ubuntu environments, always compile with static linking configurations:

### Go Static Compilation:
```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -a -installsuffix cgo -o contestant_binary .
```

### Rust Static Compilation:
Ensure the MUSL toolchain is targeted:
```bash
cargo build --target x86_64-unknown-linux-musl --release
```
