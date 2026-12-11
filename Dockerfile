FROM node:22-bookworm-slim AS frontend
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts
COPY scripts/build-office.mjs scripts/
RUN npm run build:office
FROM golang:1.23-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
COPY --from=frontend /src/web/vendor /src/web/vendor
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /agentcorp .
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* && useradd --system --uid 10001 agentcorp
WORKDIR /app
COPY --from=build /agentcorp /app/agentcorp
USER 10001
EXPOSE 8080
ENTRYPOINT ["/app/agentcorp"]
