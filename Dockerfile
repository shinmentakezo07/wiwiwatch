# syntax=docker/dockerfile:1

# --- Stage 1: build the SPA (outputs to /build/internal/api/web/dist) ---
FROM node:22-alpine AS web
WORKDIR /build/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ .
RUN npm run build

# --- Stage 2: build the Go binary (embeds the SPA) ---
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
# SPA dist is gitignored; inject the freshly built one before go:embed
COPY --from=web /build/internal/api/web/dist ./internal/api/web/dist
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

# --- Stage 3: runtime ---
FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=build /out/server /app/server
# Providers are HTTPS upstreams; ca-certificates above is required.
USER 65534:65534
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/app/server"]
