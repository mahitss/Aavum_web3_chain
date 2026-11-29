FROM golang:1.22-alpine AS build
WORKDIR /src
RUN apk add --no-cache git build-base
COPY go.mod go.sum ./
RUN i=0; until go mod download; do i=$((i+1)); if [ "$i" -gt 4 ]; then exit 1; fi; sleep 8; done
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /bin/agent-facilitator ./cmd

FROM alpine:3.19
RUN apk add --no-cache ca-certificates tzdata curl
COPY --from=build /bin/agent-facilitator /usr/local/bin/agent-facilitator
EXPOSE 8082
ENTRYPOINT ["agent-facilitator"]
