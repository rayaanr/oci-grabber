# oci-grabber

Keeps trying to launch an Oracle Cloud **Always Free** instance until capacity frees up, then prints the IP and exits. Tiny Go binary, ~15 MB RAM.

## Setup

1. Create an OCI API key: **Profile → API keys → Add API key**, and put the config snippet in `~/.oci/config`.
2. Build and run:

```bash
go build -o oci-grabber .
cp .env.example .env   # edit as needed
set -a; . ./.env; set +a
./oci-grabber
```

Everything else (ADs, subnet, Ubuntu image) is auto-discovered. It won't create a duplicate if the instance name already exists.

Building on a Mac for a Linux server:

```bash
GOOS=linux GOARCH=amd64 go build -o oci-grabber .
```

## Run on a server (systemd)

```ini
# /etc/systemd/system/oci-grabber.service
[Service]
WorkingDirectory=/root/oci-grabber
EnvironmentFile=/root/oci-grabber/.env
ExecStart=/root/oci-grabber/oci-grabber
Restart=on-failure
RestartSec=60

[Install]
WantedBy=multi-user.target
```

`systemctl enable --now oci-grabber`, then `journalctl -u oci-grabber -f`. It exits cleanly once the instance is created, so it won't restart.

> **Tip:** free-tier accounts rarely get A1 in busy regions. Upgrading to Pay As You Go (Always Free resources stay free) helps a lot.

## Options

All options are listed in [`.env.example`](.env.example).
