# Read-only collector

This standalone Go service is the replacement backend for the HomeLab OS fork. It is designed to run on the console host, bind only to loopback, and read the gateway and primary AP through a fixed SSH command allowlist. It does not install software or change gateway, firewall, proxy, DHCP, or AP configuration. The mesh child AP is not a data source.

The collector provides validated archive snapshots, archive-deduplicated day history, live telemetry, and a manually triggered speed test. The only idle gateway probe is an hourly nlbwmon read on the hour. Live telemetry can request an earlier read after five minutes; reads near an upcoming hour are coalesced. History, health and radio requests do not accelerate this schedule. A fresh database needs an initial baseline. The scheduler consults the latest stored sample on restart.

nlbwmon values include attempts later dropped by firewall rules. They are month-to-date counters, separate from live WAN measurements. The client API reports actual durationSec per observation and stepSec=0 for mixed intervals. Samples outside the selected window, spanning midnight or longer than 61 minutes remain unmeasured. An interval ending exactly at midnight belongs to the previous day unless the month changed. If a counter disappears, returns or decreases, that device is excluded for the interval. Valid peers still contribute to incomplete samples but those intervals do not count as full coverage. No hourly sample is split into synthetic five-minute readings.

The HTTP API binds to loopback by default. The static console builds to dist-console/ with /console/ as its base path. In production nginx must serve that directory under /console/ and proxy the same-origin /console/api/v1/ prefix to the loopback collector while preserving /api/v1/. External bandwidth tests are disabled unless externalSpeedTest is explicitly set to true; that option permits a manual browser-triggered request to Cloudflare's fixed public speed endpoint. LAN tests transfer fixed 2 MiB blocks to and from the collector, with uploads discarded. The endpoint accepts no target or command from the browser. Neither option runs on a timer.

The API is limited to 127.0.0.1 so it is not directly reachable on the LAN. The current nginx server is containerized, and its network mode and host mounts have not been inspected here; a container on a private bridge cannot reach host loopback. Choose and verify a local proxy path before deployment. Keep the nginx allowlist restricted to the confirmed LAN and Tailscale address ranges, and test from both allowed and disallowed networks. There is deliberately no nginx snippet that assumes the existing container networking.

Copy `config/site.example.json` to `/etc/homelab/site.json`, replace every placeholder with verified local values, and keep the resulting file and name map outside the repository. The unit file under `deploy/` expects this path. SSH keys and the pinned known-hosts file must be provisioned separately, never committed. The service rejects non-loopback listeners, non-private SSH targets, public HTTP endpoints, ambiguous traffic imports, and unsafe key files.

The existing 30-second on-demand gateway probe reads netifd WAN status and active IPv6 delegations on the same logical device. WAN state is independent of the collector host's reachability probe. The configured physical interface remains the rate source. PPP reconnects compare stable interface indices within a gateway boot. Only changes between observations can be counted: multiple reconnects between probes are not reconstructible. The local SQLite checkpoint contains hashed comparison keys and up to 90 calendar days of counts, not raw address history. A missing or damaged checkpoint does not produce a reconnect count.

The wireless probe reads `ubus call system board`, `iwinfo`, per-interface association tables, uptime, and health counters. It reports the AP's own model, firmware, kernel, uptime and wireless-interface data, plus each associated station's interface, band, RSSI, noise, SNR, link rates and connection duration. Values absent from the device output remain `null`; the collector never substitutes zero. Set `accessPoint.legacySSH` to `true` only for an AP whose verified host key requires old Dropbear/OpenSSH algorithms (`ssh-rsa` and `diffie-hellman-group14-sha1`). That option still requires strict host-key verification and dedicated-key authentication; password login and user-supplied commands are not supported.

Build and check locally with:

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o homelab-collector ./cmd/collector
```

`/api/v1/health` reports storage readiness. `/api/v1/traffic/current`, `/api/v1/traffic/days`, `/api/v1/traffic/{date}`, `/api/v1/traffic/history`, `/api/v1/traffic/samples`, and `/api/v1/telemetry` are read-only. A history result marks missing snapshots, resets, frozen counters, and partial ranges instead of filling gaps with zero. Telemetry values are cleared after their freshness window. The telemetry `accessPoint` object separates AP-reported identity and `radios` from the per-client station fields in `clients`; an unqueried interface reports no client count rather than an invented zero.

`/api/v1/speed` only reports whether external speed tests are enabled. `/api/v1/speed/ping`, `/api/v1/speed/download`, `/api/v1/speed/upload`, and `/api/v1/speed/wan` require a per-request manual marker. The WAN path uses a fixed Cloudflare hostname, has a 20-second whole-run timeout, bounds each transfer, rejects redirects, and does not inherit the host proxy or browser credentials.

The systemd unit is an example only. Nothing in this directory deploys or modifies a home device.

### Optional local observations

The server view reports the collector host's CPU, load, memory, temperature (when available) and system filesystem. For container monitoring build `go build -o docker-snapshot ./cmd/docker-snapshot` on the target platform. Install it as a root-owned executable at `/opt/homelab-os/docker-snapshot` and install the paired `deploy/homelab-docker.socket` and `deploy/homelab-docker@.service` units. Enable only the socket. Set `sources.dockerFeed` to `/run/homelab-docker.sock` and keep `dockerSocket` empty. The helper accepts no command or path and emits one filtered snapshot. Only the helper needs the Docker group. Do not grant Docker access to the HTTP service. Optional `sources.containerLinks` maps exact container names to verified private web URLs in the local configuration. Resource rates require two matching samples. Shared host networking cannot be attributed to a container.

Set `sources.openClash.countryDB` to an absolute path to a locally provisioned country MMDB (for example [MetaCubeX country.mmdb](https://github.com/MetaCubeX/meta-rules-dat/tree/release)). Use a regular file of at most 12 MiB and replace it atomically. A local worker checks every five minutes. It swaps in a verified country snapshot for future samples; missing or invalid updates leave the last usable snapshot in memory. No online lookups or DNS queries are made. Only original public destination IPs are eligible. Fake IPs, missing addresses and unmapped destinations stay unlocated. Neither exit addresses nor node names determine the destination country.

`GET /api/v1/analytics/traffic?window=24h` reports observed OpenClash bytes and sampling duration for the requested window. The collector samples connections on demand, at most once per ten seconds, caches policies and mode for one minute and version for 30 minutes, and keeps local minute aggregates for up to 90 days. They include domains, rule names, exits and known client identifiers, not raw connection IDs. Short-lived connections between observations and unobserved periods cannot be reconstructed. Connection counts refer to first observed traffic. Actual WAN and gateway totals are separate. No backfill runs on startup.
