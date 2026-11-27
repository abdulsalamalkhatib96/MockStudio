FROM golang:1.23-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /mockstudio ./cmd/mockstudio
FROM alpine:3.21
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 mockstudio
COPY --from=build /mockstudio /usr/local/bin/mockstudio
USER mockstudio
ENTRYPOINT ["mockstudio","serve","--data","/home/mockstudio/workspace.json"]
