# syntax=docker/dockerfile:1
FROM golang:1.26-alpine AS builder

RUN apk add --no-cache git openssh-client
RUN git config --global url."git@github.com:glenerpizzolato/".insteadOf "https://github.com/glenerpizzolato/"
ENV GOPRIVATE=github.com/glenerpizzolato/*

WORKDIR /app

COPY go.mod go.sum ./
RUN --mount=type=ssh ssh-keyscan github.com >> /etc/ssh/ssh_known_hosts \
    && go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -o api ./cmd/api

FROM alpine:latest

RUN apk --no-cache add ca-certificates

WORKDIR /app

COPY --from=builder /app/api .

EXPOSE 8080

CMD ["./api"]
