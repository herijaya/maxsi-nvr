FROM golang:1.25-alpine AS build
WORKDIR /src
COPY main.go index.html panel.js panel.css watch.js ./
RUN CGO_ENABLED=0 go build -trimpath -o /maxsi-nvr-ha main.go

FROM alpine:3.23
RUN apk add --no-cache ca-certificates
COPY --from=build /maxsi-nvr-ha /usr/local/bin/maxsi-nvr-ha
ENTRYPOINT ["/usr/local/bin/maxsi-nvr-ha"]
