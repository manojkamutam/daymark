# Daymark Timesheet

A lightweight, local-first timesheet app with a plain HTML/CSS/JavaScript interface, a Go HTTP server, and a local SQLite file. Both the Go backend and frontend are built and run in Docker; Go is not needed on the host.

## Features

- Record daily clock-in, clock-out, and unpaid break minutes.
- Set a day as a working day, week off, holiday, or leave.
- Weekends default to week off; weekdays default to working days.
- Count a 9-hour expectation only for working days through today.
- Show actual hours, expected hours, daily average, and positive/negative balance.
- Show remaining workdays and the average daily pace needed to meet the monthly target.
- Persist all entries in `data/timesheet.db` (SQLite).

## Run with Docker Compose

Requires Docker Engine and the Docker Compose plugin. No Go installation is needed on the host. From this folder:

```sh
docker compose up --build -d
```

Open `http://127.0.0.1:8081`. The Compose configuration builds a small runtime image and bind-mounts `./data` into the container at `/app/data`; SQLite is stored in `./data/timesheet.db` on the host and is retained when the containers are stopped or removed. If host port 8081 is also in use, set `HOST_PORT` to another available port before starting Compose; the container continues to listen on port 8080 internally.

Stop the application while retaining the database:

```sh
docker compose down
```

Rebuild after changing the source:

```sh
docker compose up --build -d
```

The container runs as UID/GID 1001 by default to match this workspace owner and allow bind-mount write access. If your host user has different IDs, set `PUID` and `PGID` in the environment before running Compose. On Linux, use your own `id -u` and `id -g` values. The web port is published on localhost only. Set `TZ` in the environment (for example `TZ=America/Los_Angeles`) if the container should use a different local timezone than UTC.

## Calculation rules

- Each working day through today contributes 9 expected hours, even when no times are entered yet.
- Actual hours are clock-out minus clock-in minus break minutes. An out time earlier than the in time is treated as an overnight shift.
- Only days marked `Working day` contribute to expected hours, actual hours, and the average. Week offs, holidays, and leave are excluded.
- Daily average is actual working hours divided by eligible working days through today. An incomplete day counts as a working day with zero recorded actual time.
- The monthly view is selected with the month control. For the current month, summary values are calculated through today; future workdays are used to estimate catch-up pace.

The server binds to `127.0.0.1` and does not expose the app to the local network by default. Back up the `data` directory to preserve your timesheet.
