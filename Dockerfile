FROM golang:alpine AS dev

WORKDIR /app

RUN apk add --no-cache git ca-certificates tzdata
ENV GOPROXY=https://proxy.golang.org,direct
RUN go install github.com/air-verse/air@latest

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ENV HTTP_HOST=0.0.0.0
ENV HTTP_PORT=8080

EXPOSE 8080

CMD ["air", "-c", ".air.toml"]

FROM golang:alpine AS build-base

WORKDIR /src

RUN apk add --no-cache git ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .

FROM build-base AS builder

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /bin/api ./cmd/api
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /bin/worker ./cmd/worker
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /bin/republish ./cmd/republish

FROM alpine:3.20 AS production

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S app -G app \
    && mkdir -p /app/uploads \
    && chown -R app:app /app

COPY --from=builder --chown=app:app /bin/api /bin/api
COPY --from=builder --chown=app:app /bin/worker /bin/worker
COPY --from=builder --chown=app:app /bin/republish /bin/republish
COPY --from=builder --chown=app:app /src/migrations /app/migrations
COPY --from=builder --chown=app:app /src/docs/openapi/openapi.yaml /app/docs/openapi/openapi.yaml

USER app

ENV HTTP_HOST=0.0.0.0
ENV HTTP_PORT=8080

EXPOSE 8080

CMD ["/bin/api"]

FROM build-base AS service-builder

ARG SERVICE
RUN --mount=type=cache,target=/root/.cache/go-build \
    case "$SERVICE" in notification|reporting|payment|ambulance|consultation|booking|identity) ;; *) exit 1 ;; esac \
    && CGO_ENABLED=0 GOOS=linux go build -p 2 -ldflags="-w -s" -o /bin/service "./services/$SERVICE/cmd" \
    && mkdir -p /service-files \
    && case "$SERVICE" in payment|ambulance|consultation|booking|identity) \
        mkdir -p "/service-files/services/$SERVICE" && cp -R "services/$SERVICE/migrations" "/service-files/services/$SERVICE/" ;; \
    esac \
    && case "$SERVICE" in identity) \
        mkdir -p /service-files/docs/openapi && cp docs/openapi/openapi.yaml /service-files/docs/openapi/ ;; \
    esac

FROM alpine:3.20 AS service

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S app -G app \
    && mkdir /app/uploads \
    && chown app:app /app/uploads
COPY --from=service-builder /bin/service /bin/service
COPY --from=service-builder /service-files/ /app/

ARG SERVICE_HTTP_PORT=28489
USER app
ENV HTTP_HOST=0.0.0.0 HTTP_PORT=$SERVICE_HTTP_PORT PAYMENT_GRPC_HOST=0.0.0.0
EXPOSE 28489 28491 28492 28493 28494 28495 28496
HEALTHCHECK CMD wget -q -O /dev/null "http://127.0.0.1:${HTTP_PORT}/api/v1/health" || exit 1
CMD ["/bin/service"]

FROM production AS default
