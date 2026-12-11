FROM golang:1.23-bookworm AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath -o /agentcorp .
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* && useradd --system --uid 10001 agentcorp
WORKDIR /app
COPY --from=build /agentcorp /app/agentcorp
USER 10001
EXPOSE 8080
ENTRYPOINT ["/app/agentcorp"]
