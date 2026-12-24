<picture>
  <source media="(prefers-color-scheme: dark)" srcset="logo/nextport-logo-dark.png">
  <img src="logo/nextport-logo-light.png" alt="nextport" width="360">
</picture>

Shows which ports this machine is using, which app has each one, and which port to use next.

One static binary, no database, no background polling. It scans when you open the page or call the API, and sleeps otherwise.

![The nextport dashboard on a desktop and a phone, suggesting port 8005](docs/overview.png)

## Screenshots

These use sample data.

### Web

| Light | Dark |
|---|---|
| ![Dashboard in light mode](docs/web-light.png) | ![Dashboard in dark mode](docs/web-dark.png) |

| Find a port, app or stack | Get several ports in a row |
|---|---|
| ![Searching for the reading stack](docs/web-search.png) | ![Three free ports in a row, 8007 to 8009](docs/web-row.png) |

| Expand an app to see each port | Sign in |
|---|---|
| ![AdGuard and Jellyfin expanded to show each port](docs/web-expanded.png) | ![Sign-in page in a desktop browser](docs/web-signin.png) |

### Phone

![The sign-in page in light and dark, and the dashboard, on a phone](docs/phone.png)

## Run

You only need `docker-compose.yml` and a `.env` file next to it:

```sh
echo "NEXTPORT_PASSWORD='your password'" > .env    # 12 characters or more
docker compose up -d
```

Then open `http://<server>:7070`. If 7070 is taken, change the left side of `7070:7070`.

To build it yourself, clone this repo and run `docker build -t ghcr.io/mstras/nextport:latest .` first.

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `PASSWORD` | required | What you sign in with, 12 characters or more. The compose file reads it from `NEXTPORT_PASSWORD` in `.env` |
| `TOKEN` | empty | Lets scripts in without signing in, 24 characters or more (`openssl rand -hex 24`) |
| `ICON` | `nextport` | `nextport`, `hermit`, `jack`, `tug`, `beacon` or `vintage` |
| `LINK_HOST` | empty | Address that port links open. Needed when you visit through a tunnel |
| `RANGE` | `8000-9999` | Where suggestions come from |
| `RESERVED` | empty | Ports never to suggest, e.g. `8123,9000-9010` |
| `PORT` | `7070` | Port nextport listens on |
| `DOCKER_HOST` | the Docker socket | Or a socket proxy, e.g. `tcp://socket-proxy:2375` (allow `CONTAINERS`) |

## Install as an app

Browsers only install apps from HTTPS addresses, so open nextport through your tunnel.

- iPhone: Share, then Add to Home Screen
- Android and desktop Chrome or Edge: Install in the browser menu

If you change `ICON` later, remove the app and install it again to update its icon.

## Icons

Set `ICON` to the name under the one you like.

![The six icons: nextport, hermit, jack, tug, beacon and vintage](docs/icons.png)

## From a script

Set `TOKEN` first.

```sh
A="Authorization: Bearer $NEXTPORT_TOKEN"
curl -sH "$A" server:7070/next            # 8005
curl -sH "$A" "server:7070/next?count=3"  # first of 3 free ports in a row
curl -sH "$A" server:7070/api/ports       # everything, as JSON
```

## What counts as used

- Ports published by running containers
- Ports a stopped container will take when it starts
- Ports opened by host-network containers and by programs outside Docker

A stopped container that uses host networking isn't counted, because Docker doesn't record its ports.
Add those to `RESERVED`.

## Security

Expose it over HTTPS only. Sign-ins last 30 days from your last visit, and changing the password signs everyone out.
After 10 wrong passwords in a minute, new sign-ins pause until the minute is up. People already signed in aren't affected.
nextport only sends read requests to Docker, but access to the Docker socket is powerful (`:ro` doesn't limit it).
`pid: host`, `SYS_PTRACE`, `DAC_READ_SEARCH` and the AppArmor exception are there to read the names of programs outside Docker.

## License

Copyright © 2026 Michael Strasser. All rights reserved. The source code is published for viewing only: it may not be used, copied, modified, hosted or redistributed without written permission. See [LICENSE](LICENSE).
