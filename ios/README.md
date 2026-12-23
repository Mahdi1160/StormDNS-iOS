# DNSBridge: StormDNS engine test for iOS

A proof of concept that runs the StormDNS client inside an iOS 15+ app and
sends one TCP request through its local SOCKS5 proxy. It is **not** a VPN and
it routes no other traffic. It is not an official app of StormDNS or any
profile provider. StormDNS is MIT licensed, see `../LICENSE`.

## Layout

| Path | Purpose |
|------|---------|
| `../mobilebridge/` | gomobile-facing Go API |
| `DNSBridge/` | UIKit app |
| `project.yml` | XcodeGen spec (no `.xcodeproj` is committed) |
| `../.github/workflows/ios-poc.yml` | Linux tests and macOS build |

## Build without a Mac

1. On GitHub, enable Actions for your fork (forks have them off by default).
2. Push to `ios-poc`. (The manual "Run workflow" button appears only once the
   workflow file is also on the default branch.)
3. Download `ios-unsigned-ipa` from the run for a phone (unzip it to get the
   **unsigned** `.ipa`). `ios-unsigned-build` holds the XCFramework, the app
   and `build-info.txt`.

## Installing on an iPhone

The CI output is unsigned and **cannot be installed as it is**. It has to be
signed with an Apple identity and a provisioning profile that covers your
device, using a bundle identifier you control (change
`PRODUCT_BUNDLE_IDENTIFIER` in `project.yml`). Third-party tools for Windows or
Linux can re-sign an app with your own Apple ID; none has been tried with this
build. No signing secrets are stored in this repository or used by CI.

## Using the app

1. Paste the `stormdns://` profile.
2. Paste resolvers or import a `.txt` file: `IP`, `IP:port`, `[IPv6]:port` or a
   CIDR with optional port; `#` starts a comment line.
3. Press **Start** and wait for `connected`.
4. Enter a test host and port and press **TCP test**. The app sends an HTTP
   `HEAD` request, so the target must be an HTTP or echo server. It must be
   **public**: the StormDNS server refuses loopback and private addresses.
   Success means response bytes came back through the tunnel.

Keep the app in the foreground. iOS suspends background apps.

## Behaviour to know about

- Resolver limits: a range may be at most /20 (IPv4) or /116 (IPv6), 4096
  resolvers in total. The same IP with two ports is rejected because the client
  would silently drop one.
- MTU parallelism is 1, so scanning a long resolver list is slow.
- **IPv6 resolvers do not work yet.** They parse, but the upstream client opens
  an IPv4-only UDP socket for tunnel traffic. Use IPv4 resolvers. This may also
  matter on IPv6-only mobile networks, which has not been tested.
- Low-resource settings are in `configValues` in `../mobilebridge/engine.go`.
  They are a starting point, not measured values.
- The SOCKS5 proxy listens on loopback with a random port and a random
  password per start.
- The key is written to a temporary config file in the app's private directory
  and removed right after the client loads it. The resolver list stays there.
- Stop can take about 20 seconds if a session handshake is in progress.

## Go tests

    go test ./...
    go test -race ./mobilebridge ./internal/client ./internal/config

`TestLoopbackTunnel` runs the real client and server on 127.0.0.1. It does not
prove that any public resolver or server works.
