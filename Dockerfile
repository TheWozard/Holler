# Builds the web app, then the Go binary with the app embedded.
# Base images are pinned exactly, like the ones in docker-compose.yml.

FROM node:26.0.0-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26.12-alpine AS server
WORKDIR /server
COPY server/go.* ./
RUN go mod download
COPY server/ ./
COPY --from=web /web/dist ./internal/web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /holler .

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=server /holler /holler
USER nonroot:nonroot
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 CMD ["/holler", "healthcheck"]
ENTRYPOINT ["/holler"]
