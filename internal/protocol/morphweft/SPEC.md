# MorphWeft v1

MorphWeft is an experimental raw IPv4/IPv6 packet transport over UDP. It interleaves packet fragments diagonally before AES-256-GCM encryption. The custom byte transformation defines the format; security depends on the cryptographic construction and private grants, not on keeping the format secret. This implementation has not received an independent security review and makes no claim of being unprecedented, undetectable, or production-ready.

The Linux adapter supplies TUN, IPv4 internet routing, per-link DNS, scoped forwarding/NAT and an authenticated privilege helper; see [Linux routing](../../../docs/linux-routing.md). IPv6 internet is blocked in that mode. A successful UDP activation alone means **raw transport ready**. The desktop reports OS routing independently. The [Windows adapter](../../../docs/windows-client.md) uses Wintun and the same packet/session boundary without changing the protocol.

## Bootstrap and adapter boundary

The existing pinned TLS 1.3 control connection authenticates grant requests:

```http
POST /v1/sessions/{sessionID}/tunnels
Content-Type: application/json
Authorization: Bearer <control token>

{"protocol":"morphweft-v1"}
```

A successful request returns HTTP 201 and a grant object with `protocol`, `grantId`, `endpoint`, `ipv4`, `ipv6`, `mtu`, `activateBy`, `expiresAt`, `c2s`, and `s2c`. Each directional object contains `key` (32 bytes), `noncePrefix` (4 bytes), and `routingTag` (16 bytes), encoded with unpadded canonical base64url. The random grant ID is also 16 bytes in base64url. Addresses are individual IP addresses, not prefixes; the tunnel MTU is 1280 bytes.

Grants and keys live in memory. They are never embedded in the reusable connection string, persisted, sent to the frontend, or included in errors. Grant/directional formatting redacts secrets. JSON serialization is intentional credential export for the authenticated TLS response.

The default server listens on UDP at its HTTPS listen address and advertises the same host/port. `--udp-listen` and `--udp-advertise` override these independently. Both TCP and UDP must be allowed through the server firewall. HTTPS proxying alone does not carry UDP.

Default leases come from `10.89.0.0/24` and `fd53:4d4e:1::/64`; `.0`/`::` and `.1`/`::1` are reserved. Up to 128 control-session owners are supported by default, configurable through `ServerConfig`. A lease stays stable across grant rotations and is released on control-session revocation. These addresses do not configure any OS interface.

The factory ID is `morphweft-v1`. Existing `protocol.Factory`, `Client`, `Server`, and `Session` interfaces remain intact. Optional interfaces provide:

- `protocol.Provisioner`: `NewClientConfig(context.Context, string) (json.RawMessage, error)` and `RevokeClient(string) error` on a running server session.
- `protocol.MonitoredSession`: `Done() <-chan struct{}` and `Err() error` for transport failure independently of HTTPS connectivity.
- `protocol.ConfigRenewingClient`: an HTTPS grant callback installed before `Connect`.
- `protocol.RenewalProvider` / `RenewalRequester`: a server soft-limit hint carried in the control heartbeat's optional `renewProtocols` array.

A client session implements `morphweft.PacketSession`: `WritePacket(ctx, []byte)` and `ReadPacket(ctx) ([]byte, error)`. A server implements `morphweft.PacketServer`: packet writes take a control-session owner ID, and reads return `PeerPacket{ClientID, Data}`. Writes copy their input and reject a full queue instead of blocking. Reads honor cancellation. The Linux adapter uses this boundary without altering the wire format.

The applications register MorphWeft by default. The server starts and attaches its provider before printing the connection string. The desktop obtains a private grant and waits for activation. Its `phase` field still describes HTTPS connectivity; `tunnel` independently reports `inactive`, `connecting`, `ready`, or `error`. `vpnAvailable` reports server adapter availability; the desktop's independent `routing` state reports its local device activation.

## Record format

All integers are unsigned big-endian. UDP payload sizes are exactly 128, 256, 512, 768, 1024, or 1232 bytes. Ordinary records use the smallest fitting bucket. Remaining plaintext bytes contain random padding. A 1232-byte UDP payload plus 8-byte UDP and 40-byte IPv6 headers fits within 1280 bytes.

| Outer field                       |    Bytes |
| --------------------------------- | -------: |
| Receiving directional routing tag |       16 |
| Record counter                    |        8 |
| AES-GCM ciphertext                | Variable |
| AES-GCM tag                       |       16 |

AES-256-GCM uses a 12-byte nonce: directional four-byte prefix followed by the eight-byte counter. The complete 24-byte outer header is authenticated as associated data. A codec serializes counter assignment, starts at zero, and refuses encryption after 2^32 records. Every transmission, including a retry, consumes a new counter. Keys are independent by direction and grant. There is no cleartext record type, ASCII signature, or extra wire-version byte; the routing tag identifies a versioned grant.

| Encrypted inner header                                    | Bytes |
| --------------------------------------------------------- | ----: |
| Type                                                      |     1 |
| Fragment count                                            |     1 |
| Inner length, including this header and excluding padding |     2 |
| Reserved, zero                                            |     4 |

| Type      | Value | Body                                             |        UDP payload size |
| --------- | ----: | ------------------------------------------------ | ----------------------: |
| DATA      |     0 | Fragment directory and woven bytes               | Smallest fitting bucket |
| OPEN      |     1 | Client challenge, 16 bytes                       |                    1232 |
| CHALLENGE |     2 | Client challenge then server challenge, 32 bytes |                    1232 |
| CONFIRM   |     3 | Server challenge, 16 bytes                       |                     128 |
| READY     |     4 | Empty                                            |                     128 |
| PING      |     5 | Random challenge, 8 bytes                        |                     128 |
| PONG      |     6 | Echoed challenge, 8 bytes                        |                     128 |
| CLOSE     |     7 | Empty                                            |                     128 |

Only DATA has fragments, from 1 through 8. Each descriptor occupies 16 bytes:

| Fragment descriptor    | Bytes |
| ---------------------- | ----: |
| Packet ID              |     8 |
| Original packet length |     2 |
| Fragment offset        |     2 |
| Fragment length        |     2 |
| Reserved, zero         |     2 |

Packet IDs start at one and increase per direction and grant. They never wrap. Original packet lengths are at most 1280 bytes. Zero-length fragments, out-of-range offsets, inconsistent directories, unknown types, and nonzero reserved fields are rejected. Ciphertext authentication and structure validation precede replay-window advancement. State-inappropriate or invalid lease traffic is discarded without a reply or liveness refresh.

### Diagonal weaving

For fragment arrays `F[0] … F[n-1]`, append bytes in this order:

```text
for column = 0 .. maximum fragment length - 1:
    for step = 0 .. n - 1:
        i = (step + column + recordCounter) mod n
        if column < length(F[i]):
            append F[i][column]
```

The directory remains before the woven data, inside encryption. Its lengths allow the inverse traversal. With counter zero, fragments `ABC` and `123` produce `A12BC3`; counter one produces `1AB23C`. Unequal lengths skip exhausted fragments. This operation is linear in payload length and is not an additional cipher.

## Activation and lifecycle

Each grant must begin activation within 30 seconds. A control session has one pending grant and up to two active grants during rotation; issuing another pending grant replaces the previous pending one.

```text
Client                               Server
OPEN(client challenge)                 ->
                                       <- CHALLENGE(client + server challenges)
CONFIRM(server challenge)               ->
                                       <- READY
```

Both challenges are fresh 16-byte cryptographic random values. The first valid OPEN pins the server peer to the sender's IP and port. OPEN and CHALLENGE use maximum-size datagrams, exercising both directions of the path without response amplification. DATA is forbidden before confirmation. Client `Connect` returns only after READY. IPv4-mapped IPv6 socket addresses are normalized before comparison.

Retries of the current logical message occur at 500, 1500, 3500, and 7500 milliseconds from activation start. The entire attempt times out after 10 seconds. Duplicate handshake messages are idempotent and reuse logical challenges, but re-encryption always consumes a fresh counter. A changed client address or port requires a fresh grant and handshake in v1; there is no automatic roaming.

PING is sent after 15 seconds without outbound traffic. A peer fails after 45 seconds without authenticated valid traffic. CLOSE is best effort. Control-session deletion, expiry, server shutdown, and client cancellation revoke or close their associated transports and grants. An idle client may take the liveness interval to notice an unreachable UDP server, independently of HTTPS connectivity.

Keys expire 10 minutes after grant issuance. Client renewal starts after eight minutes or 2^20 transmitted records. The server marks its own soft limit in `renewProtocols` on the next HTTPS heartbeat; the desktop passes that hint to the transport. Raw API integrations must likewise propagate this hint if server-to-client traffic is dominant. A configured renewal callback obtains independent new keys/tags and reactivates them on the same UDP socket. The lease and server endpoint must stay unchanged.

After readiness, new packets use the new grant. Old queued fragments may finish for five seconds, after which old routes, keys, reassembly state, and queues are discarded. Failed renewal attempts back off by at least one second; the existing grant continues only until its hard expiration or record limit. No counter is reset under an existing key. Closing a transport is idempotent; `Err` is nil for normal closure.

## Packet scheduling, limits, and delivery

The transmit queue holds at most 256 packets. Enqueue time starts a one-millisecond batching budget. Flush earlier when eight packets are queued or at least 1168 payload bytes are available. Choose the first eight queued packets at most, with one fragment per selected packet. Reserve directory space, divide the remaining byte budget equally, then distribute unused capacity in directory order. Unfinished packets rotate to the queue's tail. New packets are dropped with `ErrQueueFull` if the queue is full.

An isolated 1280-byte packet produces two records: a 1168-byte fragment in a 1232-byte datagram and its remainder in a 256-byte datagram. This overhead and up to one millisecond of batching per direction are deliberate v1 tradeoffs.

Each peer has at most 64 incomplete reassemblies and a 256 KiB storage budget. Entries expire 250 milliseconds after their first fragment. Overlapping fragments or conflicting totals poison the entry until expiry. Capacity exhaustion drops new fragments without further allocation. IPv4 header lengths, total length, and header checksum are verified; IPv6 header and payload lengths are verified. Completed packets are delivered immediately without waiting for earlier packet IDs. Client sources and server-to-client destinations must match the granted addresses.

A directional 2048-record replay window accepts authenticated reordering, drops duplicates and stale counters, and cannot be advanced by unauthenticated traffic. A lost DATA record is never retransmitted by this layer. There is no compression, FEC, global packet ordering, background cover traffic, or reliability layer. Applications retain their ordinary IP loss/reordering semantics.

`UploadedBytes` counts fragment payload bytes successfully written to UDP. `DownloadedBytes` counts complete packet bytes consumed through `ReadPacket`. Both are local-session perspectives; the server aggregates all peers. Headers, padding, control records, and partial undelivered packets are excluded from download counters.

## Validation and measured behavior

Run from the repository root:

```bash
go test -race ./internal/protocol/... ./internal/control ./internal/desktop ./cmd/server
go test ./internal/protocol/morphweft -run '^$' -fuzz '^FuzzAuthenticatedRecord$' -fuzztime=10s -parallel=4
go test ./internal/protocol/morphweft -run '^$' -fuzz '^FuzzDecode$' -fuzztime=10s -parallel=4
go test ./internal/protocol/morphweft -run '^$' -fuzz '^FuzzReassembly$' -fuzztime=10s -parallel=4
go test ./internal/protocol/morphweft -run '^$' -bench Benchmark -benchmem
```

Tests include fixed encoding/weaving vectors, malformed authenticated plaintext, unknown types, nonce uniqueness and hard limits, loss/duplication/reordering through a UDP relay, source pinning, pre-confirmation forwarding rejection, activation cancellation, grant replacement, expiry/revocation, renewal with fresh keys, memory limits, IPv4/IPv6 packet round trips, and HTTPS-to-UDP integration. Browser tests separately verify that raw readiness and loss do not imply device routing.

One development run on an Intel i7-13650HX (Go 1.26.8, Linux/amd64, 200 ms benchmark samples) measured about 12.5 microseconds for sealing/unsealing a single-fragment 1 KiB record and 13.5 microseconds for an eight-fragment woven record. Both used 1232-byte UDP payloads, or 20.31% overhead over the 1024 fragment bytes before UDP/IP headers. Isolated 1280-byte request/reply packets measured about 2.53 milliseconds on loopback with the batching policy. These are local codec/loopback measurements, not WAN throughput guarantees or a security audit.
