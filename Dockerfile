FROM golang:1.22-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /onelotus-api ./cmd/server

# distroless/static sudah bawa tzdata (dipakai untuk Asia/Jakarta)
FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=builder /onelotus-api /onelotus-api
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/onelotus-api"]
