# Build the server and embed the static frontend without requiring Go on the host.
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/daymark .

# Keep the runtime image small; SQLite data lives in the mounted /app/data folder.
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app \
    && mkdir -p /app/data \
    && chown -R app:app /app
WORKDIR /app
COPY --from=build /out/daymark /usr/local/bin/daymark
ENV TIMESHEET_ADDR=0.0.0.0:8080 \
    TIMESHEET_DATA_DIR=/app/data \
    TZ=UTC
EXPOSE 8080
USER app
VOLUME ["/app/data"]
ENTRYPOINT ["/usr/local/bin/daymark"]
