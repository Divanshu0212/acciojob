# Plain Dockerfile (no BuildKit-only features) so it builds with the legacy
# builder too. Builds natively for the host arch (e.g. on an ARM free-tier VM).

# ---- 1. web: build the SPA if web/package.json exists, else leave a stub dist
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/ ./
RUN if [ -f package.json ]; then \
      if [ -f package-lock.json ]; then npm ci; else npm install; fi && npm run build; \
    else \
      echo "web/package.json not found: skipping UI build"; \
    fi; \
    mkdir -p dist && touch dist/.gitkeep

# ---- 2. build: static Go binary with the SPA embedded
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN rm -rf web/dist
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/server ./cmd/server

# ---- 3. runtime: distroless, non-root
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /app/server
ENV HTTP_ADDR=:8080
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 CMD ["/app/server", "healthcheck"]
ENTRYPOINT ["/app/server"]
