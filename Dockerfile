FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/gateway ./cmd/gateway
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /gateway ./cmd/gateway && mkdir /seed-data

FROM scratch
WORKDIR /app
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /gateway /app/gateway
COPY --chown=65532:65532 --from=build /seed-data /data
USER 65532:65532
ENV TG_DATABASE=/data/trading.db
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/app/gateway"]
