# One image carries the API, the sandbox PSP, the seed job and the built SPA.
# Build:  docker build -t payqueue .
# Run:    docker compose up --build

FROM node:22-alpine AS web
WORKDIR /web
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM golang:1.26-alpine AS api
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mockgw ./cmd/mockgw \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/seed ./cmd/seed

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 10001 app
WORKDIR /app
COPY --from=api /out/ /app/bin/
COPY --from=web /web/dist /app/web
USER app
ENV HTTP_ADDR=:8080 \
    STATIC_DIR=/app/web \
    APP_ENV=production \
    DEV_MODE=false
EXPOSE 8080 8081
CMD ["/app/bin/server"]
