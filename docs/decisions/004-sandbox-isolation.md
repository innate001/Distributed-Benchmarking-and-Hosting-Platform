# ADR 004: Secured Sandbox Isolation for Untrusted Executables

## Status
Approved

## Context
Contestants submit compiled Linux ELF binaries or custom Docker images to be deployed and benchmarked on our platform. Since these binaries represent third-party, untrusted executable code, we must enforce rigorous isolation:
1. **Network Security:** The binary must not be allowed to open outbound internet socket connections (blocking external control loops, data exfiltration, or cloud metadata scraping like AWS EC2 metadata endpoints).
2. **Resource Exhaustion:** A poorly written or malicious binary could perform a Denial of Service (DoS) attack by leaking memory, executing infinite CPU threads, or filling local disk volumes, starving other contestant tasks on the same host node.
3. **Data Integrity:** The executable must never gain access to platform backend databases, Redis queues, or MinIO storage access credentials.

## Decision
We implement a **multi-layered unprivileged sandbox containment system** using Docker containers locally and dedicated isolated Kubernetes namespaces in production.

### 1. Zero Network Egress Policy
- In local environments, the Sandbox Scheduler spawns contestant containers on a bridge network, with blocked internet access.
- In production Kubernetes, contestant pods are deployed in a separate, isolated namespace (`quantcraft-sandboxes`). A strict Kubernetes **NetworkPolicy** blocks all egress traffic, allowing only internal DNS lookups to CoreDNS and return loops to the Scheduler and Validator services.

### 2. Strict Cgroup Resource Boundaries
Every sandbox container/pod is strictly bounded at runtime via kernel cgroups:
- **CPU Quota:** Hard limit of **2.0 CPU cores**.
- **Memory Boundary:** Limit of **4GB RAM**. If a contestant exceeds this boundary, the container is instantly OOM-killed, updating the DB submission record to `failed` with status `Out of Memory`.
- **Ephemeral Storage:** Bounded tmpfs mounts to prevent disk exhaustion.

### 3. Init-Container Credential Shielding
- To prevent contestants from scraping MinIO credentials, the contestant container has absolutely zero storage environment variables injected.
- A secure **Kubernetes Init Container** handles downloading the contestant binary from private MinIO storage using authorized IAM roles. The init container saves the binary to a shared volume and exits. The main contestant container then mounts the volume read-only, ensuring it never touches access keys.

## Consequences
- **Pros**:
  - **Host Node Safety:** Node crashes due to contestant memory leaks or infinite loops are impossible.
  - **Malicious Containment:** Banning internet egress neutralizes typical malware vectors.
  - **Zero Credential Exposure:** Storage secret tokens are never exposed to untrusted containers.
- **Cons**:
  - Some legitimate contestant libraries (like telemetry reporting modules trying to phone home) might fail when internet egress is blocked. This is documented clearly in the contestant guide.
