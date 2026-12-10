# oci-grabber

A small Go binary that keeps trying to launch an Oracle Cloud **Always Free** instance until capacity frees up. Then it prints the public IP and exits. It uses about 10–20 MB of RAM and almost no CPU while it waits.

By default, it alternates between **VM.Standard.A1.Flex** (1 OCPU / 6 GB) and **VM.Standard.E2.1.Micro**, one launch call per interval (back-to-back calls trip OCI's rate limit), using the latest Ubuntu 26.04 Minimal image for each architecture. It finds the availability domains, your public subnet and the image IDs by itself. If an instance with the same name already exists, it does nothing, so it never creates a duplicate.

## 1. One-time: create an OCI API key

1. Console → profile icon (top right) → **My profile** → **API keys** → **Add API key** → *Generate API key pair*. Download the private key.
2. Click **Add**. Oracle shows a config snippet. Copy it to `~/.oci/config` and set `key_file=` to the path of the private key you downloaded (`chmod 600` it).

## 2. Run it

Pick the binary for your machine (`darwin-arm64` for an M-series Mac, `linux-amd64` or `linux-arm64` for a server):

```bash
chmod +x oci-grabber-linux-amd64
SSH_PUBLIC_KEY="ssh-ed25519 AAAA... you@host" ./oci-grabber-linux-amd64
```

On your Mac, it reads `~/.ssh/id_ed25519.pub` automatically, so you don't need `SSH_PUBLIC_KEY` there.

To keep it running on a server after you log out:

```bash
SSH_PUBLIC_KEY="ssh-ed25519 AAAA..." nohup ./oci-grabber-linux-amd64 > grabber.log 2>&1 &
tail -f grabber.log
```

## Options (env vars)

| Var | Default | |
|---|---|---|
| `SHAPES` | `VM.Standard.A1.Flex,VM.Standard.E2.1.Micro` | Shapes to rotate through |
| `OCPUS` / `MEMORY_GB` | `1` / `6` | A1 size (free limit is 4 / 24 total) |
| `INTERVAL_SEC` | `60` | Wait between attempts (90 avoids most 429s); doubles automatically (up to 10 min) when rate-limited |
| `INSTANCE_NAME` | `free-vps` | |
| `UBUNTU_VERSION` | `26.04` | Or set `IMAGE_ID` directly |
| `SUBNET_ID`, `COMPARTMENT_ID`, `AVAILABILITY_DOMAIN` | auto | Overrides |
| `OCI_CONFIG_FILE`, `OCI_PROFILE` | `~/.oci/config`, `DEFAULT` | |
| `TELEGRAM_BOT_TOKEN` + `TELEGRAM_CHAT_ID` | — | Optional ping when it succeeds |

## Build from source

```bash
go build -trimpath -ldflags "-s -w" -o oci-grabber .
```
